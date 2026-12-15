package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/plugintest"
	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

type fakeBotHost struct {
	mu            sync.Mutex
	kv            map[string][]byte
	dispatched    []sidecar.TaskDispatchRequest
	dispatchFn    func(req sidecar.TaskDispatchRequest) (string, error)
	notifyCount   int
	repos         []sidecar.RepoSummary
	enabledAgents []sidecar.EnabledAgentSummary
	seq           int
}

func newFakeBotHost() *fakeBotHost {
	return &fakeBotHost{
		kv: make(map[string][]byte),
		repos: []sidecar.RepoSummary{
			{ID: "r1", Name: "mycode", Path: "/workspace/mycode"},
			{ID: "r2", Name: "mymail", Path: "/workspace/mymail"},
		},
		enabledAgents: []sidecar.EnabledAgentSummary{
			{
				ID:           "antigravity",
				Name:         "Antigravity",
				DefaultModel: "gemini-4-neon",
				Models: []sidecar.AgentModelSummary{
					{ID: "gemini-4-neon", Label: "Gemini 4 Neon"},
					{ID: "claude-opus-4-6", Label: "Claude Opus 4.6"},
				},
			},
			{
				ID:           "claude",
				Name:         "Claude Code",
				DefaultModel: "claude-sonnet-4",
				Models: []sidecar.AgentModelSummary{
					{ID: "claude-sonnet-4", Label: "Claude Sonnet 4"},
					{ID: "claude-opus-4", Label: "Claude Opus 4"},
				},
			},
		},
	}
}

func (f *fakeBotHost) KVGet(_ context.Context, col, key string) ([]byte, int64, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	raw, ok := f.kv[col+"/"+key]
	if !ok {
		return nil, 0, false, nil
	}
	return append([]byte(nil), raw...), 1, true, nil
}

func (f *fakeBotHost) KVPut(_ context.Context, col, key string, value []byte, _ *int64, _ int64) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.kv[col+"/"+key] = append([]byte(nil), value...)
	return 1, nil
}

func (f *fakeBotHost) WorkspaceInfo(_ context.Context) (*sidecar.WorkspaceSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return &sidecar.WorkspaceSnapshot{
		Repos:         append([]sidecar.RepoSummary(nil), f.repos...),
		EnabledAgents: append([]sidecar.EnabledAgentSummary(nil), f.enabledAgents...),
	}, nil
}

func (f *fakeBotHost) TaskDispatch(_ context.Context, req sidecar.TaskDispatchRequest) (*sidecar.TaskDispatchResult, error) {
	f.mu.Lock()
	f.dispatched = append(f.dispatched, req)
	fn := f.dispatchFn
	f.seq++
	tid := fmt.Sprintf("th-native-%d", f.seq)
	f.mu.Unlock()
	if fn != nil {
		id, err := fn(req)
		if err != nil {
			return nil, err
		}
		if id != "" {
			tid = id
		}
	}
	return &sidecar.TaskDispatchResult{ThreadID: tid}, nil
}

func (f *fakeBotHost) Notify(_ context.Context, _, _ string, _ sdui.Tone) error {
	f.mu.Lock()
	f.notifyCount++
	f.mu.Unlock()
	return nil
}

func TestAgentBotsTopicRotationGroupRoomMentionHopsAndPASS(t *testing.T) {
	plugintest.ValidateManifestFile(t, "manifest.json")

	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	mgr := newBotManager()
	mgr.nowFn = func() time.Time { return now }

	// 1. Create custom persona bot + update + duplicate + delete.
	custom, err := mgr.CreateBot(BotPersona{
		Name:         "Rust Expert",
		Handle:       "rust",
		Provider:     "codex",
		Model:        "gpt-5-codex",
		Tag:          "后端",
		SystemPrompt: "Optimize lock-free async Rust pipelines.",
	})
	if err != nil || custom.Handle != "rust" {
		t.Fatalf("CreateBot: %+v (%v)", custom, err)
	}
	updated, err := mgr.UpdateBot(custom.ID, BotPersona{
		Name:         "Rust Systems Expert",
		Handle:       "rust",
		Avatar:       "RS",
		Tag:          "系统",
		Provider:     "antigravity",
		Model:        "gemini-4-neon",
		SystemPrompt: "Optimize lock-free async Rust and Go pipelines.",
	})
	if err != nil || updated.Name != "Rust Systems Expert" || updated.Provider != "antigravity" || updated.Avatar != "RS" {
		t.Fatalf("UpdateBot: %+v (%v)", updated, err)
	}
	dup, err := mgr.DuplicateBot(custom.ID)
	if err != nil || dup.Handle != "rust-copy" {
		t.Fatalf("DuplicateBot: %+v (%v)", dup, err)
	}
	if !mgr.DeleteBot(dup.ID) {
		t.Fatal("DeleteBot(dup) returned false")
	}

	// 2. 1-on-1 context rotation after 24h idle + manual rotation + searchable archive.
	rotated, seq, err := mgr.RecordBotTurn(custom.ID, "Analyze slow query on sessions table", "Add composite index")
	if err != nil || rotated || seq != 1 {
		t.Fatalf("first turn: rotated=%v seq=%d err=%v", rotated, seq, err)
	}
	now = now.Add(25 * time.Hour)
	rotated, seq, err = mgr.RecordBotTurn(custom.ID, "Check vacuum schedule", "Run pragma optimize")
	if err != nil || !rotated || seq != 2 {
		t.Fatalf("expected rotation after 25h idle, got rotated=%v seq=%d err=%v", rotated, seq, err)
	}
	hits := mgr.SearchArchivedTranscripts(custom.ID, "slow query")
	if len(hits) != 1 || hits[0].Reason != "idle_timeout_24h" {
		t.Fatalf("expected archived transcript hit, got %+v", hits)
	}
	if _, nextSeq, err := mgr.RotateBotTopic(custom.ID, "manual_rotation"); err != nil || nextSeq != 3 {
		t.Fatalf("manual RotateBotTopic: seq=%d err=%v", nextSeq, err)
	}

	// 3. Group room enforces 2..6 members.
	if _, err := mgr.CreateRoom("too-small", []string{"architect"}); err == nil {
		t.Fatal("expected error for <2 members")
	}
	room, err := mgr.CreateRoom("Arch Council", []string{"architect", "security", "frontend"})
	if err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}

	// 4. Test @mention chaining, PASS silent suppression, and MAX_BOT_HOPS anti-loop cutoff.
	mgr.maxBotHops = 3
	mgr.settings.MaxBotHops = 3
	mgr.responderFn = func(_ context.Context, bot BotPersona, _ string) (string, error) {
		switch bot.Handle {
		case "architect":
			return "Looks solid; @security please inspect auth, @frontend can skip.", nil
		case "security":
			return "Auth is clean, handing back to @architect.", nil
		case "frontend":
			return "PASS", nil
		default:
			return "PASS", nil
		}
	}

	msgs, err := mgr.PostRoomMessage(context.Background(), room.ID, "@architect review our new Noise handshake")
	if err != nil {
		t.Fatalf("PostRoomMessage: %v", err)
	}
	if len(msgs) != 3 {
		t.Fatalf("expected 3 delivered messages bounded by maxBotHops=3, got %d: %+v", len(msgs), msgs)
	}
	for _, m := range msgs {
		if m.Sender == "frontend" {
			t.Fatalf("PASS reply from frontend should have been suppressed")
		}
		if m.Hop > 3 {
			t.Fatalf("exceeded maxBotHops=3: %+v", m)
		}
	}
	rooms := mgr.ListRooms()
	if rooms[0].PassCount != 1 {
		t.Fatalf("expected PassCount=1, got %d", rooms[0].PassCount)
	}

	// 5. PipeHarness: @bot mention search/resolve, /bot + /room commands, and full UI compliance.
	h := plugintest.StartPipeHarness(t, "mycode-agent-bots", func(in io.Reader, out io.Writer) *sidecar.Server {
		s := buildServer(in, out, mgr)
		s.OnInit(nil)
		return s
	})

	var mentionRes sidecar.MentionSearchResponse
	if err := h.Call("composer.mention_search", sidecar.MentionSearchRequest{Prefix: "bot", Query: "sec"}, &mentionRes); err != nil {
		t.Fatalf("composer.mention_search: %v", err)
	}
	if len(mentionRes.Items) != 1 || mentionRes.Items[0].Token != "@bot:security" {
		t.Fatalf("unexpected @bot mention search: %+v", mentionRes.Items)
	}

	var cmdRes sidecar.ComposerCommandInvokeResponse
	if err := h.Call("composer.invoke_command", sidecar.ComposerCommandInvokeRequest{
		Name: "bot",
		Args: "architect audit module boundaries",
	}, &cmdRes); err != nil {
		t.Fatalf("composer.invoke_command /bot: %v", err)
	}
	if !cmdRes.Handled || !strings.Contains(cmdRes.Prompt, "@architect") {
		t.Fatalf("unexpected /bot prompt injection: %+v", cmdRes)
	}

	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "page:bots", Kind: "page", Route: "bots"})
	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "settings:bots", Kind: "settings", Route: "bots"})
	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "inspector:bots_panel", Kind: "inspector", PanelID: "bots_panel"})
}

func TestAgentBotsRoundtablePipelineNativeDispatchAndKVPersistence(t *testing.T) {
	ctx := context.Background()
	host := newFakeBotHost()
	mgr := newBotManager()
	mgr.SetHost(host)
	mgr.turnTimeout = 5 * time.Second

	// 1. Native TaskDispatch + on_turn_completed hook roundtrip for multi-bot room!
	host.dispatchFn = func(req sidecar.TaskDispatchRequest) (string, error) {
		tid := fmt.Sprintf("th-room-%d", len(host.dispatched))
		go func() {
			time.Sleep(15 * time.Millisecond)
			switch {
			case strings.Contains(req.Prompt, "(@architect)"):
				mgr.HandleTurnCompleted(tid, req.Prompt, "架构分层清晰，建议 @security 检查鉴权边界。", "success")
			case strings.Contains(req.Prompt, "(@security)"):
				mgr.HandleTurnCompleted(tid, req.Prompt, "安全边界已确认无注入风险。", "success")
			default:
				mgr.HandleTurnCompleted(tid, req.Prompt, "PASS", "success")
			}
		}()
		return tid, nil
	}

	room, err := mgr.CreateRoomFromTemplate(ctx, "arch-council", "mycode")
	if err != nil {
		t.Fatalf("CreateRoomFromTemplate: %v", err)
	}
	msgs, err := mgr.PostRoomMessage(ctx, room.ID, "@architect 审查插件宿主的权限隔离")
	if err != nil {
		t.Fatalf("native TaskDispatch room post: %v", err)
	}
	if len(msgs) != 2 || msgs[0].Sender != "architect" || msgs[1].Sender != "security" {
		t.Fatalf("expected 2 chained native replies (architect -> security), got %+v", msgs)
	}

	// 2. Parallel Roundtable mode: all 3 members reply concurrently.
	rtRoom, err := mgr.CreateRoomWithOptions("Roundtable Review", "", RoomModeRoundtable, "mycode", []string{"reviewer", "security", "qa"})
	if err != nil {
		t.Fatalf("CreateRoomWithOptions(roundtable): %v", err)
	}
	mgr.responderFn = func(_ context.Context, bot BotPersona, _ string) (string, error) {
		return "Roundtable opinion from @" + bot.Handle, nil
	}
	rtMsgs, err := mgr.PostRoomMessage(ctx, rtRoom.ID, "Review PR #42")
	if err != nil || len(rtMsgs) != 3 {
		t.Fatalf("expected 3 parallel roundtable replies, got len=%d err=%v", len(rtMsgs), err)
	}

	// 3. Sequential Pipeline mode: later members see earlier member outputs in transcript.
	pipeRoom, err := mgr.CreateRoomWithOptions("Feature Pipeline", "", RoomModePipeline, "mycode", []string{"architect", "frontend", "qa"})
	if err != nil {
		t.Fatalf("CreateRoomWithOptions(pipeline): %v", err)
	}
	var sawArchInFrontend bool
	mgr.responderFn = func(_ context.Context, bot BotPersona, prompt string) (string, error) {
		if bot.Handle == "frontend" && strings.Contains(prompt, "ARCH_SPEC_V2") {
			sawArchInFrontend = true
		}
		if bot.Handle == "architect" {
			return "ARCH_SPEC_V2 ready", nil
		}
		return "Pipeline step done by @" + bot.Handle, nil
	}
	pipeMsgs, err := mgr.PostRoomMessage(ctx, pipeRoom.ID, "Design multi-bot workbench")
	if err != nil || len(pipeMsgs) != 3 || !sawArchInFrontend {
		t.Fatalf("pipeline failed: msgs=%d sawArchInFrontend=%v err=%v", len(pipeMsgs), sawArchInFrontend, err)
	}

	// 4. 1-on-1 Launch + on_turn_completed auto-updates TurnCount & persists to KV!
	mgr.responderFn = nil
	host.dispatchFn = nil
	tid, err := mgr.LaunchBotOneOnOne(ctx, "bot-architect", "检查 KV 持久化设计", "mycode")
	if err != nil || tid == "" {
		t.Fatalf("LaunchBotOneOnOne: tid=%q err=%v", tid, err)
	}
	if !mgr.HandleTurnCompleted(tid, "检查 KV 持久化设计", "已确认原子写入无竞态。", "success") {
		t.Fatal("expected HandleTurnCompleted to match 1-on-1 bound thread")
	}

	// 5. KV Persistence across cold restart!
	cfg := mgr.Settings()
	cfg.MaxBotHops = 6
	cfg.DefaultRoomMode = RoomModeRoundtable
	cfg.AllowPass = true
	cfg.TurnTimeoutSec = 120
	cfg.RoomHistoryLimit = 40
	cfg.ReplyLanguage = "zh-Hans"
	cfg.MaxTopicTurns = 50
	cfg.MaxTopicTokens = 150_000
	cfg.TopicIdleHours = 48
	cfg.MaxRoomMessages = 200
	cfg.MaxArchivedTopics = 60
	mgr.UpdateSettings(ctx, cfg)
	if _, err := mgr.CreateBot(BotPersona{
		Name:         "Persisted Bot",
		Handle:       "persisted",
		Provider:     "claude",
		SystemPrompt: "Survives sidecar restarts.",
	}); err != nil {
		t.Fatalf("CreateBot(persisted): %v", err)
	}

	restarted := newBotManager()
	restarted.SetHost(host)
	if err := restarted.LoadState(ctx); err != nil {
		t.Fatalf("LoadState after restart: %v", err)
	}
	if _, ok := restarted.FindByHandleOrID("persisted"); !ok {
		t.Fatal("expected custom bot to survive KV restart")
	}
	if arch, ok := restarted.FindByHandleOrID("architect"); !ok || arch.TurnCount != 1 {
		t.Fatalf("expected architect TurnCount=1 persisted, got %+v", arch)
	}
	if got := restarted.Settings(); got.MaxBotHops != 6 || got.DefaultRoomMode != RoomModeRoundtable || got.MaxTopicTurns != 50 {
		t.Fatalf("settings did not survive KV restart: %+v", got)
	}
	if len(restarted.ListRooms()) != 3 {
		t.Fatalf("expected 3 rooms persisted across restart, got %d", len(restarted.ListRooms()))
	}

	// 6. Verify all interactive UI tabs & form transitions validate cleanly against SDUI schema.
	for _, ev := range []sdui.UIEvent{
		{ViewID: "page:bots", ActionID: "new_room_open"},
		{ViewID: "page:bots", ActionID: "new_room_cancel"},
		{ViewID: "page:bots", ActionID: "toggle_manage_members"},
		{ViewID: "page:bots", ActionID: "insert_mention:architect"},
		{ViewID: "page:bots", ActionID: "switch_tab", FormValues: map[string]any{"bots_active_tab": float64(1)}},
		{ViewID: "page:bots", ActionID: "new_bot_open"},
		{ViewID: "page:bots", ActionID: "bot_form_cancel"},
		{ViewID: "page:bots", ActionID: "edit_bot_open"},
		{ViewID: "page:bots", ActionID: "bot_form_cancel"},
		{ViewID: "page:bots", ActionID: "switch_tab", FormValues: map[string]any{"bots_active_tab": float64(2)}},
		{ViewID: "settings:bots", ActionID: "settings_switch_tab", FormValues: map[string]any{"bots_settings_tab": float64(1)}},
		{ViewID: "settings:bots", ActionID: "settings_switch_tab", FormValues: map[string]any{"bots_settings_tab": float64(2)}},
		{ViewID: "settings:bots", ActionID: "settings_switch_tab", FormValues: map[string]any{"bots_settings_tab": float64(3)}},
		{ViewID: "settings:bots", ActionID: "open_workbench"},
	} {
		resp := handleUIEvent(ctx, ev, restarted)
		if resp == nil || resp.Root == nil {
			t.Fatalf("nil UIResponse for action %s", ev.ActionID)
		}
		if err := sdui.ValidateTree(resp.Root); err != nil {
			t.Fatalf("invalid SDUI tree for action %s: %v", ev.ActionID, err)
		}
	}

	// 6b. Verify new v2.2 settings backend actions (sidebar visibility, language directive, bulk switch, export/import, archive clear).
	expResp := handleUIEvent(ctx, sdui.UIEvent{ViewID: "settings:bots", ActionID: "export_bots_json"}, restarted)
	if expResp == nil || !strings.Contains(expResp.CopyText, `"persisted"`) {
		t.Fatalf("expected export_bots_json to copy valid JSON bundle, got %+v", expResp)
	}
	impResp := handleUIEvent(ctx, sdui.UIEvent{
		ViewID:   "settings:bots",
		ActionID: "import_bots_json",
		FormValues: map[string]any{
			"import_bots_json": `[{"name":"Go 并发专家","handle":"go-conc","provider":"codex","system_prompt":"Focus on goroutines and channels."}]`,
		},
	}, restarted)
	if impResp == nil || impResp.Toast == nil {
		t.Fatalf("expected toast from import_bots_json, got %+v", impResp)
	}
	if _, ok := restarted.FindByHandleOrID("go-conc"); !ok {
		t.Fatal("expected imported role @go-conc to exist")
	}
	restarted.DeleteBot("go-conc")
	if b, ok := restarted.FindByHandleOrID("go-conc"); ok {
		restarted.DeleteBot(b.ID)
	}

	// Verify ShowInSidebar=false sets hidden=true on sidebar_items root, then restore.
	prefOff := handleUIEvent(ctx, sdui.UIEvent{
		ViewID:   "settings:bots",
		ActionID: "save_settings_preferences",
		FormValues: map[string]any{
			"reply_lang_idx":        float64(1),
			"workspace_policy_idx":  float64(0),
			"show_in_sidebar":       false,
			"show_rooms_in_sidebar": true,
		},
	}, restarted)
	if prefOff == nil || len(prefOff.RefreshHost) == 0 {
		t.Fatalf("expected RefreshHost sidebar signal from save_settings_preferences, got %+v", prefOff)
	}
	sbHidden := renderBotsView(ctx, sdui.ViewRequest{ViewID: "sidebar_items:bots", Kind: "sidebar_section"}, restarted)
	if sbHidden == nil || sbHidden.Root == nil || sbHidden.Root.Props["hidden"] != true {
		t.Fatalf("expected hidden=true when ShowInSidebar=false, got %+v", sbHidden)
	}
	_ = handleUIEvent(ctx, sdui.UIEvent{
		ViewID:   "settings:bots",
		ActionID: "save_settings_preferences",
		FormValues: map[string]any{
			"reply_lang_idx":        float64(1),
			"workspace_policy_idx":  float64(0),
			"show_in_sidebar":       true,
			"show_rooms_in_sidebar": true,
		},
	}, restarted)

	// Verify BulkApplyAgent and reply language injection in BuildNewSessionTarget.
	if target, err := restarted.BuildNewSessionTarget("bot-architect"); err != nil || !strings.Contains(target.SystemPrompt, "简体中文") {
		t.Fatalf("expected zh-Hans language directive in BuildNewSessionTarget, got %+v err=%v", target, err)
	}
	origBots := restarted.ListBots()
	cnt, err := restarted.BulkApplyAgent(ctx, "antigravity", "gemini-4-neon")
	if err != nil || cnt != len(origBots) {
		t.Fatalf("BulkApplyAgent: cnt=%d want=%d err=%v", cnt, len(origBots), err)
	}
	for _, b := range origBots {
		_, _ = restarted.UpdateBot(b.ID, b)
	}

	// 7. Verify Bot sidebar section views, "+" popover menu, zero-warmup 1v1, direct room view, and hidden background dispatches.
	host.mu.Lock()
	var sawHiddenRoomDispatch bool
	for _, d := range host.dispatched {
		if d.HiddenFromSidebar {
			sawHiddenRoomDispatch = true
		}
	}
	host.mu.Unlock()
	if !sawHiddenRoomDispatch {
		t.Fatal("expected multi-bot group room TaskDispatch to set HiddenFromSidebar=true")
	}

	sbResp := renderBotsView(ctx, sdui.ViewRequest{ViewID: "sidebar_items:bots", Kind: "sidebar_section"}, restarted)
	if sbResp == nil || sbResp.Root == nil || len(sbResp.Root.Children) != 3 {
		t.Fatalf("expected 3 room items in sidebar_items:bots, got %+v", sbResp)
	}
	if err := sdui.ValidateTree(sbResp.Root); err != nil {
		t.Fatalf("invalid sidebar_items SDUI tree: %v", err)
	}

	popResp := renderBotsView(ctx, sdui.ViewRequest{ViewID: "popover:new_bot_menu", Kind: "popover"}, restarted)
	if popResp == nil || popResp.Root == nil {
		t.Fatal("expected popover:new_bot_menu root")
	}
	if err := sdui.ValidateTree(popResp.Root); err != nil {
		t.Fatalf("invalid popover:new_bot_menu SDUI tree: %v", err)
	}

	blankResp := handleUIEvent(ctx, sdui.UIEvent{ViewID: "popover:new_bot_menu", ActionID: "start_blank_1on1:bot-architect"}, restarted)
	if blankResp == nil || blankResp.OpenNewSession == nil || !blankResp.ClosePopover {
		t.Fatalf("expected OpenNewSession + ClosePopover from start_blank_1on1, got %+v", blankResp)
	}
	if blankResp.OpenNewSession.GroupKey != "bot" || blankResp.OpenNewSession.Badge != "@architect" || len(blankResp.OpenNewSession.Suggestions) != 4 {
		t.Fatalf("unexpected OpenNewSession payload: %+v", blankResp.OpenNewSession)
	}

	// Verify zero-warmup 1v1 thread auto-binds via persona_entity_id on first completed turn.
	if !restarted.HandleTurnCompletedWithPersona("th-zero-warmup-99", "bot-security", "审计权限边界", "未发现越权漏洞。", "success") {
		t.Fatal("expected HandleTurnCompletedWithPersona to auto-bind via persona_entity_id")
	}
	if sec, ok := restarted.FindByHandleOrID("security"); !ok || sec.TurnCount != 1 || sec.ActiveThreadID != "th-zero-warmup-99" {
		t.Fatalf("expected security bot bound to th-zero-warmup-99 with TurnCount=1, got %+v", sec)
	}

	// Verify direct full-width room view open, composer dropdowns, starter prompt fill, & exit.
	directEv := handleUIEvent(ctx, sdui.UIEvent{ViewID: "sidebar_items:bots", ActionID: "open_room_direct:" + room.ID}, restarted)
	if directEv == nil || directEv.OpenPluginTab == nil || !directEv.OpenPluginTab.Reload {
		t.Fatalf("expected OpenPluginTab{Reload:true} from open_room_direct, got %+v", directEv)
	}
	directPage := renderBotsView(ctx, sdui.ViewRequest{ViewID: "page:bots", Kind: "page", Route: "bots"}, restarted)
	if directPage == nil || directPage.Root == nil || len(directPage.Root.Children) < 3 || directPage.Root.Children[0].ID != "bots-rm-header-bar" {
		t.Fatalf("expected direct full-height room layout with bots-rm-header-bar, got %+v", directPage)
	}
	if fh, _ := directPage.Root.Props["full_height"].(bool); !fh {
		t.Fatalf("expected direct room root full_height=true, got %+v", directPage.Root.Props)
	}
	if err := sdui.ValidateTree(directPage.Root); err != nil {
		t.Fatalf("invalid direct room SDUI tree: %v", err)
	}
	fillEv := handleUIEvent(ctx, sdui.UIEvent{ViewID: "page:bots", ActionID: "fill_room_prompt:0"}, restarted)
	if fillEv == nil || fillEv.Root == nil {
		t.Fatal("expected fill_room_prompt:0 response")
	}
	restarted.mu.RLock()
	seededPrompt := restarted.ui.RoomInputSeed
	restarted.mu.RUnlock()
	if strings.TrimSpace(seededPrompt) == "" {
		t.Fatal("expected fill_room_prompt:0 to populate RoomInputSeed")
	}
	modeDDEv := handleUIEvent(ctx, sdui.UIEvent{
		ViewID:     "page:bots",
		ActionID:   "set_room_mode_dd",
		FormValues: map[string]any{"room_mode_dd_" + room.ID: float64(1)},
	}, restarted)
	if modeDDEv == nil || modeDDEv.Root == nil {
		t.Fatal("expected set_room_mode_dd response")
	}
	if gotRoom, ok := restarted.GetRoom(room.ID); !ok || gotRoom.Mode != RoomModeRoundtable {
		t.Fatalf("expected room mode switched to roundtable via dropdown, got %+v", gotRoom)
	}
	wsDDEv := handleUIEvent(ctx, sdui.UIEvent{
		ViewID:     "page:bots",
		ActionID:   "set_room_workspace_dd",
		FormValues: map[string]any{"room_ws_dd_" + room.ID: float64(1)},
	}, restarted)
	if wsDDEv == nil || wsDDEv.Root == nil {
		t.Fatal("expected set_room_workspace_dd response")
	}
	if gotRoom, ok := restarted.GetRoom(room.ID); !ok || gotRoom.WorkDir != "mycode" {
		t.Fatalf("expected room workdir bound to mycode via dropdown, got %+v", gotRoom)
	}
	// Restore quick chat + mention mode for clean baseline dump.
	_ = restarted.SetRoomWorkDir(room.ID, "")
	_ = restarted.SetRoomMode(room.ID, RoomModeMention)
	restarted.mu.Lock()
	restarted.ui.RoomInputSeed = ""
	restarted.mu.Unlock()

	exitEv := handleUIEvent(ctx, sdui.UIEvent{ViewID: "page:bots", ActionID: "exit_direct_room"}, restarted)
	if exitEv == nil || exitEv.Root == nil || exitEv.Root.Children[0].ID != "bots-hdr" {
		t.Fatalf("expected exit_direct_room to restore full workbench, got %+v", exitEv)
	}

	// 8. Verify enabled local Agents and linked Model dropdown transitions in Edit Role & Settings Bulk Switch.
	restarted.mu.Lock()
	restarted.ui.ActiveTab = 1
	restarted.ui.SelectedBotID = "bot-architect"
	restarted.mu.Unlock()
	editOpenResp := handleUIEvent(ctx, sdui.UIEvent{ViewID: "page:bots", ActionID: "edit_bot_open"}, restarted)
	if editOpenResp == nil || editOpenResp.Root == nil {
		t.Fatal("expected edit_bot_open response")
	}
	// Switch selected Agent from Antigravity (0) -> Claude Code (1) and confirm DraftBotProvider & linked Model options swap!
	provChangeResp := handleUIEvent(ctx, sdui.UIEvent{
		ViewID:     "page:bots",
		ActionID:   "bot_form_provider_change",
		FormValues: map[string]any{"bot_edit_provider_bot-architect": float64(1)},
	}, restarted)
	if provChangeResp == nil || provChangeResp.Root == nil {
		t.Fatal("expected bot_form_provider_change response")
	}
	restarted.mu.RLock()
	gotDraftProv, gotDraftModel := restarted.ui.DraftBotProvider, restarted.ui.DraftBotModel
	restarted.mu.RUnlock()
	if gotDraftProv != "claude" || gotDraftModel != "" {
		t.Fatalf("expected DraftBotProvider=claude and reset DraftBotModel='', got prov=%q model=%q", gotDraftProv, gotDraftModel)
	}
	rawProvChange, _ := json.Marshal(provChangeResp.Root)
	if !strings.Contains(string(rawProvChange), "Claude Sonnet 4") || strings.Contains(string(rawProvChange), "Gemini 4 Neon") {
		t.Fatalf("expected Claude models in linked dropdown after switching agent to claude, got %s", string(rawProvChange))
	}
	if strings.Contains(string(rawProvChange), `"cursor"`) || strings.Contains(string(rawProvChange), `"kimi"`) {
		t.Fatalf("disabled agents should not appear in enabled agent dropdown, got %s", string(rawProvChange))
	}
	_ = handleUIEvent(ctx, sdui.UIEvent{ViewID: "page:bots", ActionID: "bot_form_cancel"}, restarted)

	// Optional dump of real SDUI payloads for host desktop Visual QA rendering.
	if dumpDir := os.Getenv("MYCODE_DUMP_BOTS_SDUI_DIR"); dumpDir != "" {
		_ = os.MkdirAll(dumpDir, 0o755)
		dump := func(name string, resp *sdui.UIResponse) {
			b, err := json.Marshal(resp)
			if err != nil {
				t.Fatalf("marshal %s: %v", name, err)
			}
			if err := os.WriteFile(filepath.Join(dumpDir, name), b, 0o644); err != nil {
				t.Fatalf("write %s: %v", name, err)
			}
		}
		restarted.mu.Lock()
		restarted.ui.ActiveTab = 0
		restarted.ui.SelectedRoomID = room.ID
		restarted.ui.DirectRoomID = ""
		restarted.ui.ManagingRoomMembers = false
		restarted.ui.SettingsTab = 0
		restarted.mu.Unlock()
		dump("settings.json", renderBotsView(ctx, sdui.ViewRequest{ViewID: "settings:bots", Kind: "settings", Route: "bots"}, restarted))
		for tabIdx := 0; tabIdx < 4; tabIdx++ {
			restarted.mu.Lock()
			restarted.ui.SettingsTab = tabIdx
			restarted.mu.Unlock()
			dump(fmt.Sprintf("settings_tab%d.json", tabIdx), renderBotsView(ctx, sdui.ViewRequest{ViewID: "settings:bots", Kind: "settings", Route: "bots"}, restarted))
		}
		restarted.mu.Lock()
		restarted.ui.SettingsTab = 0
		restarted.mu.Unlock()
		dump("workbench_rooms.json", renderBotsView(ctx, sdui.ViewRequest{ViewID: "page:bots", Kind: "page", Route: "bots"}, restarted))
		restarted.mu.Lock()
		restarted.ui.ActiveTab = 1
		restarted.ui.SelectedBotID = "bot-architect"
		restarted.ui.EditingBotID = ""
		restarted.mu.Unlock()
		dump("workbench_personas.json", renderBotsView(ctx, sdui.ViewRequest{ViewID: "page:bots", Kind: "page", Route: "bots"}, restarted))
		restarted.mu.Lock()
		restarted.ui.ActiveTab = 1
		restarted.ui.SelectedBotID = "bot-architect"
		restarted.ui.EditingBotID = "bot-architect"
		restarted.ui.DraftBotProvider = "antigravity"
		restarted.ui.DraftBotModel = "gemini-4-neon"
		restarted.mu.Unlock()
		dump("workbench_edit_bot.json", renderBotsView(ctx, sdui.ViewRequest{ViewID: "page:bots", Kind: "page", Route: "bots"}, restarted))
		restarted.mu.Lock()
		restarted.ui.EditingBotID = ""
		restarted.mu.Unlock()
		dump("inspector.json", renderBotsView(ctx, sdui.ViewRequest{ViewID: "inspector:bots_panel", Kind: "inspector", PanelID: "bots_panel"}, restarted))
		restarted.mu.Lock()
		restarted.ui.DirectRoomID = room.ID
		restarted.ui.SelectedRoomID = room.ID
		restarted.mu.Unlock()
		dump("sidebar_items.json", renderBotsView(ctx, sdui.ViewRequest{ViewID: "sidebar_items:bots", Kind: "sidebar_section"}, restarted))
		dump("popover_menu.json", renderBotsView(ctx, sdui.ViewRequest{ViewID: "popover:new_bot_menu", Kind: "popover"}, restarted))
		dump("direct_room.json", renderBotsView(ctx, sdui.ViewRequest{ViewID: "page:bots", Kind: "page", Route: "bots"}, restarted))
		// Also dump fresh empty direct room to audit centered hero + 2x2 prompt cards + docked composer.
		restarted.ClearRoomMessages(room.ID)
		restarted.mu.Lock()
		restarted.ui.DirectRoomID = room.ID
		restarted.ui.SelectedRoomID = room.ID
		restarted.ui.RoomInputSeed = ""
		restarted.mu.Unlock()
		dump("direct_room_empty.json", renderBotsView(ctx, sdui.ViewRequest{ViewID: "page:bots", Kind: "page", Route: "bots"}, restarted))
	}
}

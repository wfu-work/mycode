package mycodeui

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
	"mycode/internal/pluginhost"
	"mycode/internal/storage"
)

func TestSidebarPluginBotSectionEndToEndAndVisualQA(t *testing.T) {
	rawManifest, err := os.ReadFile(filepath.Join("..", "..", "plugins", "agent-bots", "manifest.json"))
	if err != nil {
		t.Fatalf("read agent-bots manifest: %v", err)
	}
	var mf plugin.Manifest
	if err := json.Unmarshal(rawManifest, &mf); err != nil {
		t.Fatalf("unmarshal agent-bots manifest: %v", err)
	}
	if err := plugin.ValidateManifest(mf); err != nil {
		t.Fatalf("ValidateManifest(agent-bots): %v", err)
	}
	if len(mf.SidebarSections) != 1 || mf.SidebarSections[0].ID != "bot" {
		t.Fatalf("expected sidebar_sections[0].id=bot, got %+v", mf.SidebarSections)
	}

	loadDump := func(name string) *sdui.UIResponse {
		dir := os.Getenv("MYCODE_LOAD_BOTS_SDUI_DIR")
		if dir == "" {
			return nil
		}
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil
		}
		var out sdui.UIResponse
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("unmarshal %s: %v", name, err)
		}
		return &out
	}

	sidebarResp := loadDump("sidebar_items.json")
	if sidebarResp == nil {
		sidebarResp = &sdui.UIResponse{Root: &sdui.UINode{
			ID: "bots-sidebar-items-root", Kind: sdui.NodeColumn, Props: map[string]any{"gap": 4},
			Children: []sdui.UINode{
				{
					ID: "sb-room-1", Kind: sdui.NodeListItem, ActionID: "open_room_direct:room-1",
					Props: map[string]any{
						"title":    "架构评审会",
						"meta":     sdui.LocalizedText{"zh-Hans": "3人", "en": "3"},
						"dot_tone": "success",
						"icon":     "users",
						"selected": true,
					},
				},
			},
		}}
	}
	popoverResp := loadDump("popover_menu.json")
	if popoverResp == nil {
		popoverResp = &sdui.UIResponse{Root: &sdui.UINode{
			ID: "bots-popover-root", Kind: sdui.NodeColumn, Props: map[string]any{"gap": 8},
			Children: []sdui.UINode{
				{ID: "bots-pop-lbl", Kind: sdui.NodeText, Props: map[string]any{"text": sdui.LocalizedText{"zh-Hans": "选择角色发起 1v1 对话（零预热直入主题）"}}},
				{
					ID: "bots-pop-bot-arch", Kind: sdui.NodeListItem, ActionID: "start_blank_1on1:bot-architect",
					Props: map[string]any{
						"title": "系统架构师", "subtitle": "@architect · antigravity",
						"meta": "架构", "meta_badge": true, "dense": true, "icon": "bot",
					},
				},
				{
					ID: "bots-pop-new-room", Kind: sdui.NodeListItem, ActionID: "open_create_room_workbench",
					Props: map[string]any{
						"title": sdui.LocalizedText{"zh-Hans": "新建自定义协作群聊…"},
						"meta":  "2–6人", "dense": true, "icon": "users",
					},
				},
			},
		}}
	}
	directRoomResp := loadDump("direct_room.json")
	if directRoomResp == nil {
		directRoomResp = &sdui.UIResponse{Root: &sdui.UINode{
			ID: "bots-page-root", Kind: sdui.NodeColumn, Props: map[string]any{"full_height": true, "gap": 0},
			Children: []sdui.UINode{
				{ID: "bots-rm-header-bar", Kind: sdui.NodeRow, Children: []sdui.UINode{
					{ID: "bots-direct-open-wb", Kind: sdui.NodeButton, ActionID: "exit_direct_room", Props: map[string]any{"label": sdui.LocalizedText{"zh-Hans": "工作台"}}},
				}},
				{ID: "bots-direct-body", Kind: sdui.NodeText, Props: map[string]any{"text": "Architecture Review Direct Transcript"}},
			},
		}}
	}
	directRoomEmptyResp := loadDump("direct_room_empty.json")
	fullWorkbenchResp := loadDump("workbench_rooms.json")
	if fullWorkbenchResp == nil {
		fullWorkbenchResp = &sdui.UIResponse{Root: &sdui.UINode{
			ID: "bots-page-root", Kind: sdui.NodeColumn, Props: map[string]any{"gap": 14},
			Children: []sdui.UINode{
				{ID: "bots-hdr", Kind: sdui.NodeText, Props: map[string]any{"text": sdui.LocalizedText{"zh-Hans": "角色协作工作台"}}},
			},
		}}
	}

	curPage := fullWorkbenchResp
	ctx := context.Background()
	mgr, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir: t.TempDir(),
		Role:    plugin.RoleDesktop,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close(ctx) }()

	inProc := mf
	inProc.Runtime = plugin.RuntimeInProcess
	if err := mgr.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{
		ID:                 inProc.ID,
		CurrentVersion:     inProc.Version,
		Enabled:            true,
		Verified:           true,
		State:              plugin.StateRunning,
		Source:             "official",
		Manifest:           inProc,
		GrantedPermissions: inProc.Permissions,
	}, &pluginhost.InProcessHandler{
		RenderView: func(_ context.Context, req pluginhost.ViewRequest) (*sdui.UIResponse, error) {
			switch {
			case req.Kind == "sidebar_section" || strings.HasPrefix(req.ViewID, "sidebar_items"):
				return sidebarResp, nil
			case req.Kind == "popover" || strings.HasPrefix(req.ViewID, "popover:"):
				return popoverResp, nil
			default:
				return curPage, nil
			}
		},
		HandleEvent: func(_ context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
			switch {
			case strings.HasPrefix(ev.ActionID, "start_blank_1on1:"):
				return &sdui.UIResponse{
					ClosePopover: true,
					OpenNewSession: &sdui.NewSessionTarget{
						GroupKey:     "bot",
						PluginID:     mf.ID,
						EntityID:     "bot-architect",
						Title:        "系统架构师",
						Badge:        "@architect",
						Avatar:       "ARC",
						Subtitle:     "专注模块化架构设计、包边界划分、状态不变量与并发安全性演进方案。",
						SystemPrompt: "You are @architect. Keep module boundaries strict.",
						Provider:     "antigravity",
						Suggestions: []string{
							"评估左侧边栏插件分组插槽的边界与解耦方案",
							"排查关键状态流转中的潜在竞态与一致性风险",
							"为即将开发的新功能规划清晰的数据结构与接口契约",
							"识别当前架构中的技术债并给出分阶段重构路径",
						},
					},
				}, nil
			case strings.HasPrefix(ev.ActionID, "open_room_direct:"):
				curPage = directRoomResp
				return &sdui.UIResponse{
					ClosePopover:  true,
					OpenPluginTab: &sdui.PluginTabTarget{PluginID: mf.ID, Route: "bots", Reload: true},
					RefreshHost:   []string{"sidebar"},
				}, nil
			case ev.ActionID == "open_full_workbench" || ev.ActionID == "exit_direct_room":
				curPage = fullWorkbenchResp
				return &sdui.UIResponse{
					Root:          fullWorkbenchResp.Root,
					ClosePopover:  true,
					OpenPluginTab: &sdui.PluginTabTarget{PluginID: mf.ID, Route: "bots", Reload: true},
					RefreshHost:   []string{"sidebar"},
				}, nil
			default:
				return curPage, nil
			}
		},
	}); err != nil {
		t.Fatalf("RegisterInProcessPlugin: %v", err)
	}

	app, tester := newHeadlessApp(false, "zh-Hans")
	defer app.Close()
	prefsPath := filepath.Join(t.TempDir(), "preferences.json")
	app.PrefsPath = prefsPath

	repoDir := t.TempDir()
	app.Repos = []Repo{{ID: "repo-mycode", Name: "mycode", Path: repoDir, BaseBranch: "main"}}
	app.Threads = []*Thread{
		{
			ID: "th-repo-1", RepoID: "repo-mycode", Title: "插件宿主侧边栏解耦",
			Workspace: WorkspaceMainRepo, WorktreePath: repoDir, Branch: "main",
			Provider: ProviderAntigravity, ModelLabel: "Antigravity", Status: StatusReady,
			LastActiveAt: time.Now(),
		},
		{
			ID: "th-chat-1", Title: "AI Identity Inquiry",
			Workspace: WorkspaceQuick, Provider: ProviderAntigravity, ModelLabel: "Antigravity", Status: StatusReady,
			LastActiveAt: time.Now(),
		},
		{
			ID: "th-hidden-bg", Title: "HIDDEN_BG_GROUP_TURN",
			Workspace: WorkspaceQuick, Provider: ProviderClaude, ModelLabel: "Claude", Status: StatusReady,
			SidebarGroup: "bot", HiddenFromSidebar: true,
			LastActiveAt: time.Now(),
		},
		{
			ID: "th-bot-sec", Title: "安全审计专家 · 沙箱权限复核",
			Workspace: WorkspaceQuick, Provider: ProviderCodex, ModelLabel: "Codex", Status: StatusReady,
			SidebarGroup: "bot", SidebarBadge: "@security", SourcePlugin: mf.ID, PersonaEntityID: "bot-security",
			LastActiveAt: time.Now(),
		},
	}
	app.AttachPluginManager(mgr)
	app.selectThread("th-bot-sec")
	app.Sync()
	tester.Frame()

	// 1. Verify Roles section appears directly below Chats, hidden thread is absent, and @security is under Roles.
	chatsRect, ok := tester.Find("对话")
	if !ok {
		t.Fatalf("expected 对话 section header, got %v", tester.Texts())
	}
	botRect, ok := tester.Find("角色")
	if !ok {
		t.Fatalf("expected dynamic 角色 section header, got %v", tester.Texts())
	}
	if botRect.Y <= chatsRect.Y {
		t.Fatalf("expected 角色 section (Y=%.1f) below 对话 (Y=%.1f)", botRect.Y, chatsRect.Y)
	}
	if tester.HasText("HIDDEN_BG_GROUP_TURN") {
		t.Fatal("hidden background group-room thread must never appear in sidebar")
	}
	secRect, ok := tester.Find("安全审计专家 · 沙箱权限复核")
	if !ok || secRect.Y <= botRect.Y {
		t.Fatalf("expected 1v1 bot thread under Bot section (botY=%.1f, secY=%.1f)", botRect.Y, secRect.Y)
	}
	if !tester.HasText("@security") {
		t.Fatalf("expected @security badge rendered in sidebar and subheader, got %v", tester.Texts())
	}

	shotDir := os.Getenv("MYCODE_SCREENSHOT_DIR")
	capture := func(base string) {
		if shotDir == "" {
			return
		}
		app.ThemeMode = 1
		app.Sync()
		tester.Frame()
		settleTesterSpring(tester)
		savePNG(t, filepath.Join(shotDir, base+"-light.png"), tester.Image())
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		settleTesterSpring(tester)
		savePNG(t, filepath.Join(shotDir, base+"-dark.png"), tester.Image())
		app.ThemeMode = 1
		app.Sync()
		tester.Frame()
	}

	// 2. Click "+" on Roles section header -> opens sidebar-anchored New Role Session popover!
	if err := tester.Click("新建角色会话"); err != nil {
		t.Fatalf("click 角色 + button: %v", err)
	}
	app.Sync()
	tester.Frame()
	if !tester.HasText("选择角色发起 1v1 对话（零预热直入主题）") {
		t.Fatalf("expected new bot menu popover opened, got %v", tester.Texts())
	}
	capture("bot-sidebar-popover")

	// 3. Click "系统架构师" inside popover -> closes popover and opens Zero-Warmup 1v1 Blank Canvas!
	if err := tester.Click("系统架构师"); err != nil {
		t.Fatalf("click 系统架构师 in popover: %v", err)
	}
	app.Sync()
	tester.Frame()
	if !tester.HasText("与 系统架构师 开始 1v1 对话") {
		t.Fatalf("expected zero-warmup 1v1 blank canvas, got %v", tester.Texts())
	}
	if app.pluginUI.popover.Open {
		t.Fatal("expected sidebar popover closed after selecting persona")
	}
	capture("bot-blank-1on1")

	// 4. Send first real prompt on Zero-Warmup 1v1 Blank Canvas -> creates thread under Bot (NOT Chats) without leaking SystemPrompt!
	tab := app.activeTab()
	if tab == nil || tab.NewSessionPersona == nil {
		t.Fatal("expected active blank tab bound to NewSessionPersona")
	}
	tab.NewPrompt = "评估左侧边栏插件分组插槽的边界"
	app.createThreadInTab(app.focusedPane(), tab)
	app.Sync()
	tester.Frame()
	created := app.activeThread()
	if created == nil {
		t.Fatal("expected thread created from zero-warmup persona blank canvas")
	}
	if created.SidebarGroup != "bot" || created.SidebarBadge != "@architect" || created.PersonaEntityID != "bot-architect" {
		t.Fatalf("unexpected created thread metadata: group=%q badge=%q entity=%q", created.SidebarGroup, created.SidebarBadge, created.PersonaEntityID)
	}
	if len(created.Messages) == 0 || strings.Contains(created.Messages[0].Text, "[Persona Instructions]") {
		t.Fatalf("user bubble must stay clean without system prompt boilerplate, got %+v", created.Messages)
	}
	if !tester.HasText("@architect") {
		t.Fatalf("expected @architect badge in sidebar/subheader after first turn, got %v", tester.Texts())
	}
	capture("bot-active-1on1")

	// Verify persistence round-trip preserves SidebarGroup / SidebarBadge / HiddenFromSidebar / PluginSectionCollapsed.
	app.togglePluginSectionCollapsed("bot")
	persisted := make(chan error, 1)
	app.savePreferencesAfter(func(err error) { persisted <- err })
	if err := <-persisted; err != nil {
		t.Fatalf("savePreferencesAfter: %v", err)
	}
	savedPrefs, err := storage.Load(prefsPath)
	if err != nil {
		t.Fatalf("storage.Load: %v", err)
	}
	if !savedPrefs.Sidebar.PluginSectionCollapsed["bot"] {
		t.Fatalf("expected PluginSectionCollapsed[bot]=true persisted, got %+v", savedPrefs.Sidebar.PluginSectionCollapsed)
	}
	var foundSavedBot, foundSavedHidden bool
	for _, st := range savedPrefs.Threads {
		if st.ID == created.ID && st.SidebarGroup == "bot" && st.SidebarBadge == "@architect" && st.PersonaEntityID == "bot-architect" {
			foundSavedBot = true
		}
		if st.ID == "th-hidden-bg" && st.HiddenFromSidebar {
			foundSavedHidden = true
		}
	}
	if !foundSavedBot || !foundSavedHidden {
		t.Fatalf("expected persisted bot/hidden thread metadata, foundBot=%v foundHidden=%v", foundSavedBot, foundSavedHidden)
	}
	// Expand Bot section back for direct room visual QA.
	app.togglePluginSectionCollapsed("bot")
	app.Sync()
	tester.Frame()

	// 5. Click group room in left Bot section -> opens Full-Height Native-Style Direct Room View!
	if err := tester.Click("架构评审会"); err != nil {
		t.Fatalf("click group room in left Bot section: %v", err)
	}
	app.Sync()
	tester.Frame()
	if !tester.HasText("工作台") {
		t.Fatalf("expected direct full-height room view with 工作台 button, got %v", tester.Texts())
	}
	capture("bot-direct-room")

	// 5b. Render empty Direct Room View (centered hero + 2x2 prompt cards + docked composer) + open upward mode dropdown.
	if directRoomEmptyResp != nil {
		curPage = directRoomEmptyResp
		app.reloadPluginPageViews(mf.ID, "bots")
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			app.Sync()
			tester.Frame()
			if tester.HasText("评审当前核心模块架构边界与并发安全风险") {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		if !tester.HasText("评审当前核心模块架构边界与并发安全风险") {
			t.Fatalf("expected direct room empty hero 2x2 prompt cards rendered, got %v", tester.Texts())
		}
		capture("bot-direct-room-empty")
		if err := tester.Click("@提及路由"); err != nil {
			t.Fatalf("click composer mode dropdown trigger @提及路由: %v", err)
		}
		app.Sync()
		tester.Frame()
		if !tester.HasText("并发圆桌") || !tester.HasText("顺序流水线") {
			t.Fatalf("expected upward composer mode dropdown options visible, got %v", tester.Texts())
		}
		capture("bot-direct-room-dd")
	}

	// 6. Disable mycode-agent-bots plugin -> Roles section vanishes cleanly from sidebar!
	if err := mgr.SetEnabled(ctx, mf.ID, false); err != nil {
		t.Fatalf("SetEnabled(false): %v", err)
	}
	app.selectThread("th-chat-1")
	app.RefreshPluginUI()
	app.Sync()
	tester.Frame()
	if tester.HasText("角色") || tester.HasText("新建角色会话") || tester.HasText("架构评审会") {
		t.Fatalf("expected 角色 section completely hidden when plugin is disabled, got %v", tester.Texts())
	}
	if !tester.HasText("对话") || !tester.HasText("AI Identity Inquiry") {
		t.Fatalf("expected 对话 section intact after disabling Bot plugin, got %v", tester.Texts())
	}
}

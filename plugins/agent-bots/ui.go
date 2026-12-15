package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
)

func fitRow(id string, gap float64, justify, align string, children ...sdui.UINode) sdui.UINode {
	return sdui.UINode{
		ID:   id,
		Kind: sdui.NodeRow,
		Props: map[string]any{
			"gap":         gap,
			"justify":     justify,
			"align":       align,
			"fit_content": true,
		},
		Children: children,
	}
}

func wrapRow(id string, gap float64, children ...sdui.UINode) sdui.UINode {
	return sdui.UINode{
		ID:   id,
		Kind: sdui.NodeRow,
		Props: map[string]any{
			"gap":   gap,
			"align": "center",
			"wrap":  true,
		},
		Children: children,
	}
}

func iconButton(id string, label any, variant, icon, actionID string, disabled bool) sdui.UINode {
	props := map[string]any{
		"label":   label,
		"variant": variant,
	}
	if icon != "" {
		props["icon"] = icon
	}
	if disabled {
		props["disabled"] = true
	}
	return sdui.UINode{
		ID:       id,
		Kind:     sdui.NodeButton,
		ActionID: actionID,
		Props:    props,
	}
}

func roomModeLabel(mode RoomMode) sdui.LocalizedText {
	switch normalizeRoomMode(string(mode)) {
	case RoomModeRoundtable:
		return sdui.Bi("圆桌并发评审", "Parallel Roundtable")
	case RoomModePipeline:
		return sdui.Bi("顺序流水线", "Sequential Pipeline")
	default:
		return sdui.Bi("@提及智能路由", "@Mention Routing")
	}
}

func roomModeShort(mode RoomMode) sdui.LocalizedText {
	switch normalizeRoomMode(string(mode)) {
	case RoomModeRoundtable:
		return sdui.Bi("并发圆桌", "Roundtable")
	case RoomModePipeline:
		return sdui.Bi("顺序接力", "Pipeline")
	default:
		return sdui.Bi("@提及路由", "@Mention")
	}
}

func botToneForHandle(handle string) sdui.Tone {
	switch strings.ToLower(strings.TrimSpace(handle)) {
	case "architect":
		return sdui.ToneAccent
	case "security":
		return sdui.ToneDanger
	case "frontend":
		return sdui.ToneSuccess
	case "reviewer":
		return sdui.ToneWarning
	case "qa":
		return sdui.ToneSuccess
	case "dba":
		return sdui.ToneAccent
	default:
		return sdui.ToneNeutral
	}
}

func renderBotsView(ctx context.Context, req sdui.ViewRequest, mgr *botManager) *sdui.UIResponse {
	switch {
	case req.Kind == "sidebar_section" || strings.HasPrefix(req.ViewID, "sidebar_items"):
		return renderSidebarItemsView(mgr)
	case req.Kind == "popover" || strings.HasPrefix(req.ViewID, "popover:"):
		return renderNewBotMenuPopover(mgr)
	case req.Kind == "inspector":
		return renderInspectorView(mgr)
	case req.Kind == "settings":
		return renderSettingsView(ctx, mgr)
	default:
		return renderWorkbenchPage(ctx, mgr)
	}
}

func renderSidebarItemsView(mgr *botManager) *sdui.UIResponse {
	cfg := mgr.Settings()
	if !cfg.ShowInSidebar {
		root := sdui.UINode{
			ID:    "bots-sidebar-items-root",
			Kind:  sdui.NodeColumn,
			Props: map[string]any{"gap": 4, "hidden": true},
		}
		return &sdui.UIResponse{Root: &root}
	}
	rooms := mgr.ListRooms()
	mgr.mu.RLock()
	directID := mgr.ui.DirectRoomID
	mgr.mu.RUnlock()

	var items []sdui.UINode
	if cfg.ShowRoomsInSidebar {
		items = make([]sdui.UINode, 0, len(rooms))
		for _, r := range rooms {
			dot := ""
			if r.Running {
				dot = "success"
			}
			items = append(items, sdui.UINode{
				ID:       "sb-room-" + r.ID,
				Kind:     sdui.NodeListItem,
				ActionID: "open_room_direct:" + r.ID,
				Props: map[string]any{
					"title":    r.Name,
					"subtitle": roomModeShort(r.Mode),
					"meta":     sdui.Bi(fmt.Sprintf("%d人", len(r.MemberIDs)), fmt.Sprintf("%d", len(r.MemberIDs))),
					"dot_tone": dot,
					"icon":     "users",
					"selected": directID != "" && directID == r.ID,
				},
			})
		}
	}
	root := sdui.Column("bots-sidebar-items-root", 4, items...)
	return &sdui.UIResponse{Root: &root}
}

func renderNewBotMenuPopover(mgr *botManager) *sdui.UIResponse {
	bots := mgr.ListBots()
	mgr.mu.RLock()
	q := strings.ToLower(strings.TrimSpace(mgr.ui.NewBotMenuSearch))
	rawSearch := mgr.ui.NewBotMenuSearch
	mgr.mu.RUnlock()

	var botItems []sdui.UINode
	for _, b := range bots {
		if q != "" &&
			!strings.Contains(strings.ToLower(b.Name), q) &&
			!strings.Contains(strings.ToLower(b.Handle), q) &&
			!strings.Contains(strings.ToLower(b.Tag), q) &&
			!strings.Contains(strings.ToLower(b.Provider), q) {
			continue
		}
		meta := b.Tag
		if meta == "" {
			meta = b.Avatar
		}
		botItems = append(botItems, sdui.UINode{
			ID:       "bots-pop-bot-" + b.ID,
			Kind:     sdui.NodeListItem,
			ActionID: "start_blank_1on1:" + b.ID,
			Tone:     botToneForHandle(b.Handle),
			Props: map[string]any{
				"title":      b.Name,
				"subtitle":   fmt.Sprintf("@%s · %s", b.Handle, b.Provider),
				"meta":       meta,
				"meta_badge": meta != "",
				"dense":      true,
				"icon":       "bot",
			},
		})
	}
	if len(botItems) == 0 {
		botItems = append(botItems, sdui.TextL("bots-pop-empty", sdui.Bi("未找到匹配的角色", "No matching personas"), 12, "regular", true, sdui.ToneNeutral))
	}

	children := []sdui.UINode{
		{
			ID:       "bots-pop-search",
			Kind:     sdui.NodeInput,
			BindKey:  "new_bot_menu_search",
			ActionID: "search_new_bot_menu",
			Props: map[string]any{
				"variant":     "search",
				"placeholder": sdui.Bi("筛选角色名称或 @handle…", "Filter persona name or @handle…"),
				"value":       rawSearch,
			},
		},
		sdui.TextL("bots-pop-1on1-lbl", sdui.Bi("选择角色发起 1v1 对话（零预热直入主题）", "Start 1-on-1 Chat (Zero-Warmup)"), 11, "medium", true, sdui.ToneNeutral),
		sdui.Scroll("bots-pop-bot-scroll", 244, 4, botItems...),
		sdui.Divider("bots-pop-div-1"),
		sdui.TextL("bots-pop-room-lbl", sdui.Bi("多角色协作群聊", "Multi-Bot Group Rooms"), 11, "medium", true, sdui.ToneNeutral),
		{
			ID:       "bots-pop-new-room",
			Kind:     sdui.NodeListItem,
			ActionID: "open_create_room_workbench",
			Props: map[string]any{
				"title":    sdui.Bi("新建自定义协作群聊…", "Create Custom Group Room…"),
				"subtitle": sdui.Bi("自由挑选 2–6 位角色并配置协作模式", "Pick 2–6 personas & collaboration mode"),
				"meta":     sdui.Bi("2–6人", "2–6"),
				"dense":    true,
				"icon":     "users",
			},
		},
		{
			ID:       "bots-pop-tpl-room",
			Kind:     sdui.NodeListItem,
			ActionID: "quick_create_room_direct:fullstack-pipeline",
			Props: map[string]any{
				"title":      sdui.Bi("一键开箱：全栈方案流水线", "Quick Preset: Full-Stack Pipeline"),
				"subtitle":   "@architect @dba @frontend @qa",
				"meta":       sdui.Bi("模板", "Preset"),
				"meta_badge": true,
				"dense":      true,
				"icon":       "sparkles",
			},
		},
		sdui.Divider("bots-pop-div-2"),
		iconButton("bots-pop-open-wb", sdui.Bi("管理全部角色人设与历史归档", "Manage Personas & Topic Archives"), "ghost", "users", "open_full_workbench", false),
	}

	root := sdui.Column("bots-popover-root", 8, children...)
	return &sdui.UIResponse{Root: &root}
}

func renderInspectorView(mgr *botManager) *sdui.UIResponse {
	bots := mgr.ListBots()
	rooms := mgr.ListRooms()
	runningCount := 0
	for _, r := range rooms {
		if r.Running {
			runningCount++
		}
	}

	var children []sdui.UINode
	statusLabel := sdui.Bi(fmt.Sprintf("%d 个角色 · %d 个群聊", len(bots), len(rooms)), fmt.Sprintf("%d bots · %d rooms", len(bots), len(rooms)))
	statusTone := sdui.ToneAccent
	if runningCount > 0 {
		statusLabel = sdui.Bi(fmt.Sprintf("%d 个群聊协作运行中", runningCount), fmt.Sprintf("%d room(s) active", runningCount))
		statusTone = sdui.ToneSuccess
	}

	children = append(children,
		sdui.CardL(
			"bots-insp-hero",
			sdui.Bi("角色协作快捷召唤", "Role Collaboration"),
			sdui.Bi("输入 @bot: 引用人设，或一键发起 1v1 / 进入多角色群聊", "Type @bot: in chat, launch 1-on-1, or open multi-role rooms"),
			statusLabel,
			statusTone,
			sdui.Row("bots-insp-actions", 8, "start", "center",
				iconButton("bots-insp-open-wb", sdui.Bi("打开角色协作工作台", "Open Workbench"), "primary", "users", "open_workbench", false),
			),
		),
	)

	if len(rooms) > 0 {
		roomItems := make([]sdui.UINode, 0, min(3, len(rooms)))
		for _, r := range rooms[:min(3, len(rooms))] {
			dot := "neutral"
			meta := sdui.Bi(fmt.Sprintf("%d 人 · %d 消息", len(r.MemberIDs), len(r.Messages)), fmt.Sprintf("%d bots · %d msgs", len(r.MemberIDs), len(r.Messages)))
			if r.Running {
				dot = "success"
				meta = sdui.Bi("协作中…", "Running…")
			}
			roomItems = append(roomItems, sdui.UINode{
				ID:       "bots-insp-room-" + r.ID,
				Kind:     sdui.NodeListItem,
				ActionID: "open_room:" + r.ID,
				Props: map[string]any{
					"title":      r.Name,
					"subtitle":   roomModeShort(r.Mode),
					"meta":       meta,
					"meta_badge": r.Running,
					"dot_tone":   dot,
					"dense":      true,
					"icon":       "users",
				},
			})
		}
		children = append(children, sdui.CardL(
			"bots-insp-rooms",
			sdui.Bi("协作群聊", "Group Rooms"),
			sdui.Bi("点击直达对应群聊房间", "Click to open room in workbench"),
			fmt.Sprintf("%d", len(rooms)),
			sdui.ToneNeutral,
			roomItems...,
		))
	}

	botItems := make([]sdui.UINode, 0, len(bots))
	for _, b := range bots {
		botItems = append(botItems, sdui.UINode{
			ID:       "bots-insp-bot-" + b.ID,
			Kind:     sdui.NodeListItem,
			ActionID: "launch_bot_1on1:" + b.ID,
			Tone:     botToneForHandle(b.Handle),
			Props: map[string]any{
				"title":      fmt.Sprintf("%s (@%s)", b.Name, b.Handle),
				"subtitle":   fmt.Sprintf("%s · Topic #%d (%d 轮)", b.Provider, b.TopicSeq, b.TurnCount),
				"meta":       sdui.Bi("发起 1v1", "1-on-1"),
				"meta_badge": true,
				"dense":      true,
				"icon":       "bot",
			},
		})
	}
	children = append(children, sdui.CardL(
		"bots-insp-list",
		sdui.Bi("可用角色目录", "Persona Directory"),
		sdui.Bi("点击任意角色即可在主对话区发起 1v1 专属会话", "Click any bot to start a dedicated 1-on-1 thread"),
		fmt.Sprintf("%d", len(bots)),
		sdui.ToneAccent,
		botItems...,
	))

	root := sdui.Column("bots-insp-root", 12, children...)
	return &sdui.UIResponse{Root: &root}
}

var (
	turnTimeoutOptions = []int{60, 120, 180, 300}
	roomHistoryOptions = []int{10, 20, 40}
	replyLangOptions   = []string{"auto", "zh-Hans", "en"}
	wsPolicyOptions    = []string{"active_project", "quick"}
)

func intOptionIndex(opts []int, val, fallback int) int {
	for i, o := range opts {
		if o == val {
			return i
		}
	}
	return fallback
}

func strOptionIndex(opts []string, val string, fallback int) int {
	for i, o := range opts {
		if o == val {
			return i
		}
	}
	return fallback
}

func renderSettingsView(ctx context.Context, mgr *botManager) *sdui.UIResponse {
	bots := mgr.ListBots()
	rooms := mgr.ListRooms()
	cfg := mgr.Settings()
	nativeHost := mgr.HasNativeHost()
	enabledAgents := mgr.EnabledAgents(ctx)

	mgr.mu.RLock()
	stTab := mgr.ui.SettingsTab
	confirmClear := mgr.ui.ConfirmClearArchives
	remoteStatus := mgr.ui.RemoteTestStatus
	remoteTone := mgr.ui.RemoteTestTone
	bulkProv := mgr.ui.BulkAgentProvider
	bulkModel := mgr.ui.BulkAgentModel
	mgr.mu.RUnlock()

	totalArchives := 0
	for _, b := range bots {
		totalArchives += len(b.ArchivedTopics)
	}

	channelLabel := sdui.Bi("本机桌面直连", "Native Desktop")
	channelSub := sdui.Bi("零配置自动调用本机已装 Agent", "Zero-config local agent dispatch")
	channelTone := sdui.ToneSuccess
	if !nativeHost {
		channelLabel = sdui.Bi("远程 RPC 回退", "Remote RPC")
		channelSub = sdui.Bi("通过下方服务器地址转发", "Via remote MyCode Server URL")
		channelTone = sdui.ToneWarning
	}

	topBar := sdui.Row(
		"bots-set-topbar", 10, "space-between", "center",
		fitRow(
			"bots-set-tabs-wrap", 0, "start", "center",
			sdui.Segmented(
				"bots-set-seg",
				"bots_settings_tab",
				[]any{
					sdui.Bi("协作与偏好", "Collaboration"),
					sdui.Bi("轮换与存储", "Rotation & Storage"),
					sdui.Bi("批量管理", "Roles & Agents"),
					sdui.Bi("备份与连接", "Backup & Remote"),
				},
				stTab,
				"settings_switch_tab",
			),
		),
		fitRow(
			"bots-set-right", 8, "end", "center",
			sdui.StatusPillL("bots-set-pill", channelLabel, channelTone),
			iconButton("bots-set-open-wb", sdui.Bi("打开角色协作工作台", "Open Workbench"), "primary", "users", "open_workbench", false),
		),
	)

	kpis := sdui.Grid(
		"bots-set-kpis", 3, 12,
		sdui.KpiL("bots-set-kpi-bots", sdui.Bi("已配置角色", "Configured Roles"), fmt.Sprintf("%d", len(bots)), sdui.Bi("支持 @bot: 引用与 1v1 对话", "Ready for @bot & 1-on-1"), sdui.ToneAccent),
		sdui.KpiL("bots-set-kpi-rooms", sdui.Bi("多角色协作房间", "Group Rooms"), fmt.Sprintf("%d", len(rooms)), sdui.Bi(fmt.Sprintf("已归档 %d 个历史话题", totalArchives), fmt.Sprintf("%d archived topics", totalArchives)), sdui.ToneSuccess),
		sdui.KpiL("bots-set-kpi-chan", sdui.Bi("执行通道", "Execution Mode"), channelLabel, channelSub, channelTone),
	)

	var bodyCards []sdui.UINode
	switch stTab {
	case 1:
		clearLbl := sdui.Bi("清空全部历史归档", "Clear All Archives")
		clearVar := "secondary"
		if confirmClear {
			clearLbl = sdui.Bi(fmt.Sprintf("再次点击确认清空（共 %d 份）", totalArchives), fmt.Sprintf("Confirm Clear (%d)", totalArchives))
			clearVar = "danger"
		}
		bodyCards = append(bodyCards,
			sdui.CardL(
				"bots-set-rotation-card",
				sdui.Bi("1v1 长对话自动话题轮换", "1-on-1 Topic Auto-Rotation"),
				sdui.Bi("当与同一角色的对话过长或变冷时，自动归档摘要并切入新话题，避免上下文膨胀降智", "Auto-archive summaries and rotate to a fresh topic when sessions grow long or idle"),
				nil,
				sdui.ToneNeutral,
				sdui.Switch("bots-set-rot-enabled", "auto_rotate_enabled", "启用 1v1 话题自动归档轮换（关闭后将一直延续当前话题）", cfg.AutoRotateEnabled, ""),
				sdui.Grid("bots-set-rot-grid", 3, 12,
					sdui.InputL("bots-set-max-turns", "max_topic_turns", sdui.Bi("单话题最大轮数", "Max Turns / Topic"), "30", fmt.Sprintf("%d", cfg.MaxTopicTurns)),
					sdui.InputL("bots-set-max-tok", "max_topic_tokens", sdui.Bi("单话题估算 Token 上限", "Token Budget"), "120000", fmt.Sprintf("%d", cfg.MaxTopicTokens)),
					sdui.InputL("bots-set-idle-h", "topic_idle_hours", sdui.Bi("空闲变冷超时（小时）", "Idle Timeout (h)"), "24", fmt.Sprintf("%d", cfg.TopicIdleHours)),
				),
				sdui.Switch("bots-set-carry-sum", "carry_archive_summary", "开启新话题时自动继承上一段归档摘要（保持跨话题记忆连贯）", cfg.CarryArchiveSummary, ""),
				sdui.Row("bots-set-rot-act", 8, "end", "center",
					iconButton("bots-set-rot-save", sdui.Bi("保存轮换策略", "Save Rotation Policy"), "primary", "check_circle", "save_settings_rotation", false),
				),
			),
			sdui.CardL(
				"bots-set-storage-card",
				sdui.Bi("历史保留上限与存储维护", "Retention Limits & Maintenance"),
				sdui.Bi("控制本地 KV 存储的房间消息与归档保留上限，保持读写轻量稳定", "Bound retained room messages and per-role archives in local KV storage"),
				sdui.Bi(fmt.Sprintf("当前 %d 份归档", totalArchives), fmt.Sprintf("%d archives", totalArchives)),
				sdui.ToneNeutral,
				sdui.Grid("bots-set-stor-grid", 2, 12,
					sdui.InputL("bots-set-max-rm", "max_room_messages", sdui.Bi("单房间最大保留消息数（20–500）", "Max Messages / Room (20–500)"), "120", fmt.Sprintf("%d", cfg.MaxRoomMessages)),
					sdui.InputL("bots-set-max-arc", "max_archived_topics", sdui.Bi("单角色最大保留归档数（5–200）", "Max Archives / Role (5–200)"), "40", fmt.Sprintf("%d", cfg.MaxArchivedTopics)),
				),
				sdui.Row("bots-set-stor-act", 8, "space-between", "center",
					iconButton("bots-set-clear-arc", clearLbl, clearVar, "trash", "clear_all_archives", totalArchives == 0),
					iconButton("bots-set-stor-save", sdui.Bi("保存存储上限", "Save Retention Limits"), "primary", "check_circle", "save_settings_storage", false),
				),
			),
		)

	case 2:
		agentIDs, agentLabels, agentIdx := buildAgentSelectOptions(enabledAgents, bulkProv, false)
		activeBulkProv := ""
		if agentIdx >= 0 && agentIdx < len(agentIDs) {
			activeBulkProv = agentIDs[agentIdx]
		}
		_, bulkModelLabels, bulkModelIdx := buildModelDropdownOptions(
			enabledAgents,
			activeBulkProv,
			bulkModel,
			sdui.Bi("保留原模型 / 跟随 Agent 默认", "Keep Current / Follow Agent Default"),
		)
		existingHandles := make(map[string]bool, len(bots))
		roleRows := make([]sdui.UINode, 0, len(bots))
		for _, b := range bots {
			existingHandles[strings.ToLower(b.Handle)] = true
			sub := fmt.Sprintf("@%s · %s", b.Handle, b.Provider)
			if b.Model != "" {
				sub += " · " + b.Model
			}
			roleRows = append(roleRows, sdui.UINode{
				ID:       "bots-set-role-" + b.ID,
				Kind:     sdui.NodeListItem,
				ActionID: "settings_edit_bot:" + b.ID,
				Tone:     botToneForHandle(b.Handle),
				Props: map[string]any{
					"title":      b.Name,
					"subtitle":   sub,
					"meta":       sdui.Bi(fmt.Sprintf("Topic #%d · %d 轮", b.TopicSeq, b.TurnCount), fmt.Sprintf("#%d · %d turns", b.TopicSeq, b.TurnCount)),
					"meta_badge": b.TurnCount > 0,
					"dense":      true,
					"icon":       "bot",
				},
			})
		}
		missingExtras := 0
		for _, tpl := range extraBotTemplates {
			if !existingHandles[strings.ToLower(tpl.Handle)] {
				missingExtras++
			}
		}
		extraBtnLbl := sdui.Bi(fmt.Sprintf("一键补充 %d 个扩展角色（PM / DevOps / 性能）", missingExtras), fmt.Sprintf("Add %d Extra Presets", missingExtras))
		if missingExtras == 0 {
			extraBtnLbl = sdui.Bi("全部扩展角色已就绪", "All Extra Presets Added")
		}

		bodyCards = append(bodyCards,
			sdui.CardL(
				"bots-set-bulk-card",
				sdui.Bi("一键批量切换底层 Agent", "Bulk Switch Agent Provider"),
				sdui.Bi("仅列出本机已启用的编码 Agent，切换 Agent 后右侧模型下拉列表自动联动刷新", "Only locally enabled coding agents are listed; model dropdown updates automatically"),
				sdui.Bi(fmt.Sprintf("共 %d 位角色", len(bots)), fmt.Sprintf("%d roles", len(bots))),
				sdui.ToneAccent,
				sdui.Grid("bots-set-bulk-grid", 2, 12,
					sdui.UINode{
						ID:       "bots-set-bulk-prov",
						Kind:     sdui.NodeSelect,
						BindKey:  "bulk_agent_provider",
						ActionID: "bulk_agent_provider_change",
						Props: map[string]any{
							"label":    sdui.Bi("目标底层 Agent（本机已启用）", "Target Enabled Agent"),
							"options":  agentLabels,
							"selected": agentIdx,
							"variant":  "dropdown",
						},
					},
					sdui.UINode{
						ID:       "bots-set-bulk-model-" + activeBulkProv,
						Kind:     sdui.NodeSelect,
						BindKey:  "bulk_agent_model_" + activeBulkProv,
						ActionID: "bulk_agent_model_change",
						Props: map[string]any{
							"label":    sdui.Bi("统一指定模型（可选）", "Target Model (Optional)"),
							"options":  bulkModelLabels,
							"selected": bulkModelIdx,
							"variant":  "dropdown",
						},
					},
				),
				sdui.Row("bots-set-bulk-act", 8, "end", "center",
					iconButton("bots-set-bulk-apply", sdui.Bi("批量应用到全部角色", "Apply to All Roles"), "primary", "check_circle", "bulk_apply_agent", len(bots) == 0 || len(agentIDs) == 0),
				),
			),
			sdui.CardL(
				"bots-set-roles-card",
				sdui.Bi("已配置角色与扩展包总览", "Configured Roles & Presets"),
				sdui.Bi("点击任意角色可直达工作台编辑其专属系统人设与工作区绑定", "Click any role to edit its system instructions and workspace binding"),
				fmt.Sprintf("%d", len(bots)),
				sdui.ToneNeutral,
				sdui.Column("bots-set-roles-list", 4, roleRows...),
				sdui.Row("bots-set-roles-act", 8, "space-between", "center",
					iconButton("bots-set-add-extras", extraBtnLbl, "secondary", "sparkles", "add_all_extra_templates", missingExtras == 0),
					iconButton("bots-set-restore-2", sdui.Bi("恢复缺失的内置角色", "Restore Built-in Roles"), "secondary", "refresh", "restore_default_bots", false),
				),
			),
		)

	case 3:
		var remoteChildren []sdui.UINode
		remoteChildren = append(remoteChildren,
			sdui.InputL("bots-set-url", "mycode_server_url", sdui.Bi("远程 MyCode 服务地址", "MyCode Server URL"), "http://127.0.0.1:9420", cfg.ServerURL),
			sdui.UINode{
				ID:      "bots-set-token",
				Kind:    sdui.NodeSecretInput,
				BindKey: "mycode_token",
				Props: map[string]any{
					"label":       sdui.Bi("API 访问令牌", "API Token"),
					"placeholder": sdui.Bi("仅远程服务鉴权时需要", "Only required for remote server auth"),
					"value":       cfg.Token,
				},
			},
		)
		if remoteStatus != "" {
			tone := remoteTone
			if tone == "" {
				tone = sdui.ToneNeutral
			}
			remoteChildren = append(remoteChildren, sdui.StatusPillL("bots-set-remote-probe", remoteStatus, tone))
		}
		remoteChildren = append(remoteChildren, sdui.Row("bots-set-adv-act", 8, "space-between", "center",
			iconButton("bots-set-remote-test", sdui.Bi("测试连通性", "Test Connection"), "secondary", "refresh", "test_remote_connection", false),
			iconButton("bots-set-adv-save", sdui.Bi("保存连接配置", "Save Connection"), "primary", "check_circle", "save_settings_remote", false),
		))

		bodyCards = append(bodyCards,
			sdui.CardL(
				"bots-set-backup-card",
				sdui.Bi("角色配置备份与 JSON 导入", "Backup & JSON Import"),
				sdui.Bi("将全部角色人设与策略导出为 JSON 供团队共享或换机迁移；导入时自动跳过已存在的 @handle", "Export roles & policies as JSON to share or migrate; import merges new handles safely"),
				nil,
				sdui.ToneNeutral,
				sdui.Row("bots-set-exp-row", 8, "space-between", "center",
					sdui.TextL("bots-set-exp-hint", sdui.Bi("导出 JSON 会自动剔除敏感远程访问令牌", "Exported JSON automatically strips sensitive remote tokens"), 12, "regular", true, sdui.ToneNeutral),
					iconButton("bots-set-export-btn", sdui.Bi("导出全部角色 JSON", "Copy Export JSON"), "secondary", "copy", "export_bots_json", false),
				),
				sdui.UINode{
					ID:      "bots-set-import-input",
					Kind:    sdui.NodeInput,
					BindKey: "import_bots_json",
					Props: map[string]any{
						"label":       sdui.Bi("粘贴角色 JSON（支持导出的整包或角色数组）", "Paste Roles JSON (bundle or array)"),
						"placeholder": sdui.Bi(`{"bots":[{"name":"Rust 专家","handle":"rust","provider":"claude","system_prompt":"..."}]}`, `{"bots":[{"name":"Rust Expert","handle":"rust","provider":"claude","system_prompt":"..."}]}`),
						"multiline":   true,
					},
				},
				sdui.Row("bots-set-imp-act", 8, "end", "center",
					iconButton("bots-set-import-btn", sdui.Bi("合并导入角色", "Merge Import Roles"), "primary", "plus", "import_bots_json", false),
				),
			),
			sdui.CardL(
				"bots-set-adv-card",
				sdui.Bi("远程 MyCode Server 备选通道", "Remote MyCode Server Fallback"),
				sdui.Bi("桌面端默认通过本机原生通道直连全部 Agent，无需配置；仅在无桌面宿主或跨机代理时使用", "Desktop uses native zero-config dispatch by default; fill only for remote server fallback"),
				sdui.Bi("可选", "Optional"),
				sdui.ToneNeutral,
				remoteChildren...,
			),
		)

	default:
		bodyCards = append(bodyCards,
			sdui.CardL(
				"bots-set-guard-card",
				sdui.Bi("群聊协作默认策略与防环护栏", "Collaboration Defaults & Loop Guard"),
				sdui.Bi("控制多角色房间内的接力跳数、响应超时、上下文消息条数与通知策略", "Configure hop limits, per-turn timeout, transcript window, PASS suppression, and notifications"),
				nil,
				sdui.ToneNeutral,
				sdui.Select(
					"bots-set-def-mode",
					"default_room_mode_idx",
					sdui.Bi("新建房间默认协作模式", "Default Room Mode"),
					[]any{
						sdui.Bi("@提及智能路由（推荐）", "@Mention Routing (Recommended)"),
						sdui.Bi("圆桌并发评审", "Parallel Roundtable"),
						sdui.Bi("顺序流水线接力", "Sequential Pipeline"),
					},
					roomModeIndex(cfg.DefaultRoomMode),
					"",
				),
				sdui.Grid("bots-set-guard-grid", 3, 12,
					sdui.InputL("bots-set-max-hops", "max_bot_hops", sdui.Bi("最大连续接力跳数（1–12）", "Max Hops (1–12)"), "4", fmt.Sprintf("%d", cfg.MaxBotHops)),
					sdui.Select(
						"bots-set-timeout",
						"turn_timeout_idx",
						sdui.Bi("单角色单轮等待超时", "Per-Turn Timeout"),
						[]any{"60s", "120s", "180s", "300s"},
						intOptionIndex(turnTimeoutOptions, cfg.TurnTimeoutSec, 2),
						"",
					),
					sdui.Select(
						"bots-set-hist",
						"room_history_idx",
						sdui.Bi("群聊携带最近消息数", "Context History Window"),
						[]any{"10 条", "20 条", "40 条"},
						intOptionIndex(roomHistoryOptions, cfg.RoomHistoryLimit, 1),
						"",
					),
				),
				sdui.Switch("bots-set-allow-pass", "allow_pass", "允许无关角色回复 PASS 静默跳过（减少无效刷屏）", cfg.AllowPass, ""),
				sdui.Switch("bots-set-notify-done", "notify_on_room_complete", "群聊轮次完成时发送系统桌面通知", cfg.NotifyOnRoomComplete, ""),
				sdui.Row("bots-set-guard-act", 8, "end", "center",
					iconButton("bots-set-guard-save", sdui.Bi("保存协作策略", "Save Collaboration Policy"), "primary", "check_circle", "save_settings_guardrails", false),
				),
			),
			sdui.CardL(
				"bots-set-pref-card",
				sdui.Bi("全局默认偏好与侧边栏注入", "Global Preferences & Sidebar Integration"),
				sdui.Bi("自定义回复语言约束、1v1 默认工作区以及主界面左侧「角色」分组的显示方式", "Configure reply language constraint, 1-on-1 workspace default, and left sidebar Roles section"),
				nil,
				sdui.ToneNeutral,
				sdui.Grid("bots-set-pref-grid", 2, 12,
					sdui.Select(
						"bots-set-lang",
						"reply_lang_idx",
						sdui.Bi("默认回复语言约束", "Reply Language Constraint"),
						[]any{
							sdui.Bi("跟随应用语言（默认）", "Follow App Language"),
							sdui.Bi("强制简体中文", "Always Simplified Chinese"),
							sdui.Bi("强制英文", "Always English"),
						},
						strOptionIndex(replyLangOptions, cfg.ReplyLanguage, 0),
						"",
					),
					sdui.Select(
						"bots-set-wspol",
						"workspace_policy_idx",
						sdui.Bi("1v1 新建默认工作区", "1-on-1 Default Workspace"),
						[]any{
							sdui.Bi("跟随角色绑定 / 活跃项目", "Role Default / Active Project"),
							sdui.Bi("默认轻量无目录对话", "Always Quick Lightweight Chat"),
						},
						strOptionIndex(wsPolicyOptions, cfg.OneOnOneWorkspacePolicy, 0),
						"",
					),
				),
				sdui.Switch("bots-set-show-sb", "show_in_sidebar", "在主界面左侧边栏显示「角色」分组（随时一键发起 1v1 与群聊）", cfg.ShowInSidebar, ""),
				sdui.Switch("bots-set-show-sb-rm", "show_rooms_in_sidebar", "在左侧「角色」分组内同时展示协作群聊房间", cfg.ShowRoomsInSidebar, ""),
				sdui.Row("bots-set-pref-act", 8, "space-between", "center",
					iconButton("bots-set-restore", sdui.Bi("恢复缺失的内置角色", "Restore Built-in Roles"), "secondary", "refresh", "restore_default_bots", false),
					iconButton("bots-set-pref-save", sdui.Bi("保存默认偏好", "Save Preferences"), "primary", "check_circle", "save_settings_preferences", false),
				),
			),
		)
	}

	rootChildren := append([]sdui.UINode{topBar, kpis}, bodyCards...)
	root := sdui.Column("bots-settings-root", 14, rootChildren...)
	return &sdui.UIResponse{Root: &root}
}

func renderWorkbenchPage(ctx context.Context, mgr *botManager) *sdui.UIResponse {
	bots := mgr.ListBots()
	rooms := mgr.ListRooms()
	projects, enabledAgents := mgr.WorkspaceSnapshotData(ctx)

	mgr.mu.RLock()
	uiSt := mgr.ui
	mgr.mu.RUnlock()

	totalArchives := 0
	for _, b := range bots {
		totalArchives += len(b.ArchivedTopics)
	}
	runningRooms := 0
	for _, r := range rooms {
		if r.Running {
			runningRooms++
		}
	}

	if uiSt.DirectRoomID != "" {
		if room, ok := mgr.GetRoom(uiSt.DirectRoomID); ok {
			botByID := make(map[string]BotPersona, len(bots))
			for _, b := range bots {
				botByID[b.ID] = b
			}
			root := renderRoomWorkspace(mgr, room, bots, botByID, projects, uiSt, true)
			return &sdui.UIResponse{Root: &root}
		}
	}

	hdrActions := []sdui.UINode{
		iconButton("bots-hdr-new-room", sdui.Bi("新建群聊", "New Room"), "secondary", "plus", "new_room_open", false),
		iconButton("bots-hdr-new-bot", sdui.Bi("新建角色", "New Bot"), "primary", "plus", "new_bot_open", false),
	}

	statusPill := sdui.StatusPillL("bots-wb-status", sdui.Bi("本机直连就绪", "Native Dispatch Ready"), sdui.ToneSuccess)
	if runningRooms > 0 {
		statusPill = sdui.UINode{
			ID:   "bots-wb-status",
			Kind: sdui.NodeStatusPill,
			Tone: sdui.ToneAccent,
			Props: map[string]any{
				"label":    sdui.Bi(fmt.Sprintf("%d 个房间协作中", runningRooms), fmt.Sprintf("%d room(s) running", runningRooms)),
				"spinning": true,
			},
		}
	} else if !mgr.HasNativeHost() {
		statusPill = sdui.StatusPillL("bots-wb-status", sdui.Bi("远程 RPC 模式", "Remote RPC"), sdui.ToneWarning)
	}

	navRow := sdui.Row(
		"bots-wb-nav", 10, "space-between", "center",
		fitRow(
			"bots-wb-tabs", 0, "start", "center",
			sdui.Segmented(
				"bots-tab-seg",
				"bots_active_tab",
				[]any{
					sdui.Bi(fmt.Sprintf("协作群聊 (%d)", len(rooms)), fmt.Sprintf("Group Rooms (%d)", len(rooms))),
					sdui.Bi(fmt.Sprintf("角色目录 (%d)", len(bots)), fmt.Sprintf("Personas (%d)", len(bots))),
					sdui.Bi(fmt.Sprintf("话题归档 (%d)", totalArchives), fmt.Sprintf("Archives (%d)", totalArchives)),
				},
				uiSt.ActiveTab,
				"switch_tab",
			),
		),
		fitRow("bots-wb-nav-right", 8, "end", "center", statusPill),
	)

	var content sdui.UINode
	switch uiSt.ActiveTab {
	case 1:
		content = renderPersonasTab(mgr, bots, projects, enabledAgents, uiSt)
	case 2:
		content = renderArchivesTab(mgr, bots, uiSt)
	default:
		content = renderGroupRoomsTab(mgr, bots, rooms, projects, uiSt)
	}

	root := sdui.Column(
		"bots-page-root",
		14,
		sdui.PageHeader(
			"bots-hdr",
			sdui.Bi("角色协作工作台", "Role Collaboration Workbench"),
			sdui.Bi("定制专职 AI 角色并在多角色房间内协同讨论——免配置直连本机各类 Agent，支持 @提及路由、并发圆桌与顺序流水线", "Design specialist AI roles and collaborate in multi-role rooms with native zero-config dispatch"),
			hdrActions...,
		),
		navRow,
		content,
	)
	return &sdui.UIResponse{Root: &root}
}

func formString(vals map[string]any, key string) string {
	if vals == nil {
		return ""
	}
	if s, ok := vals[key].(string); ok {
		return s
	}
	return ""
}

func formInt(vals map[string]any, key string, fallback int) int {
	if vals == nil {
		return fallback
	}
	switch v := vals[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			return n
		}
	}
	return fallback
}

func formBool(vals map[string]any, key string, fallback bool) bool {
	if vals == nil {
		return fallback
	}
	if b, ok := vals[key].(bool); ok {
		return b
	}
	return fallback
}

func handleUIEvent(ctx context.Context, ev sdui.UIEvent, mgr *botManager) *sdui.UIResponse {
	viewKind := "page"
	switch {
	case strings.HasPrefix(ev.ViewID, "settings"):
		viewKind = "settings"
	case strings.HasPrefix(ev.ViewID, "inspector"):
		viewKind = "inspector"
	case strings.HasPrefix(ev.ViewID, "popover:"):
		viewKind = "popover"
	case strings.HasPrefix(ev.ViewID, "sidebar_items"):
		viewKind = "sidebar_section"
	}
	rerender := func(toast *sdui.ToastMessage) *sdui.UIResponse {
		resp := renderBotsView(ctx, sdui.ViewRequest{ViewID: ev.ViewID, Kind: viewKind, Route: "bots"}, mgr)
		resp.Toast = toast
		return resp
	}

	act := strings.TrimSpace(ev.ActionID)
	switch {
	case act == "open_workbench" || act == "open_full_workbench":
		mgr.mu.Lock()
		mgr.ui.DirectRoomID = ""
		mgr.ui.CreatingRoom = false
		mgr.ui.CreatingBot = false
		mgr.mu.Unlock()
		resp := rerender(nil)
		resp.ClosePopover = true
		resp.OpenPluginTab = &sdui.PluginTabTarget{PluginID: "mycode-agent-bots", Route: "bots", Reload: true}
		resp.RefreshHost = []string{"sidebar"}
		return resp

	case act == "exit_direct_room":
		mgr.mu.Lock()
		mgr.ui.DirectRoomID = ""
		mgr.mu.Unlock()
		resp := rerender(nil)
		resp.RefreshHost = []string{"sidebar"}
		return resp

	case strings.HasPrefix(act, "open_room_direct:"):
		roomID := strings.TrimPrefix(act, "open_room_direct:")
		mgr.mu.Lock()
		mgr.ui.ActiveTab = 0
		mgr.ui.SelectedRoomID = roomID
		mgr.ui.DirectRoomID = roomID
		mgr.ui.CreatingRoom = false
		mgr.ui.ManagingRoomMembers = false
		mgr.mu.Unlock()
		resp := rerender(nil)
		resp.ClosePopover = true
		resp.OpenPluginTab = &sdui.PluginTabTarget{PluginID: "mycode-agent-bots", Route: "bots", Reload: true}
		resp.RefreshHost = []string{"sidebar"}
		return resp

	case act == "search_new_bot_menu":
		mgr.mu.Lock()
		mgr.ui.NewBotMenuSearch = strings.TrimSpace(formString(ev.FormValues, "new_bot_menu_search"))
		mgr.mu.Unlock()
		return rerender(nil)

	case act == "open_create_room_workbench":
		bots := mgr.ListBots()
		draft := make(map[string]bool)
		for i, b := range bots {
			if i < 3 {
				draft[b.ID] = true
			}
		}
		mgr.mu.Lock()
		mgr.ui.DirectRoomID = ""
		mgr.ui.ActiveTab = 0
		mgr.ui.CreatingRoom = true
		mgr.ui.ManagingRoomMembers = false
		mgr.ui.DraftRoomMembers = draft
		mgr.ui.DraftRoomMode = mgr.settings.DefaultRoomMode
		mgr.mu.Unlock()
		resp := rerender(nil)
		resp.ClosePopover = true
		resp.OpenPluginTab = &sdui.PluginTabTarget{PluginID: "mycode-agent-bots", Route: "bots", Reload: true}
		return resp

	case strings.HasPrefix(act, "quick_create_room_direct:"):
		tplID := strings.TrimPrefix(act, "quick_create_room_direct:")
		projects := mgr.WorkspaceProjects(ctx)
		defaultProj := ""
		if len(projects) > 0 {
			defaultProj = projects[0]
		}
		room, err := mgr.CreateRoomFromTemplate(ctx, tplID, defaultProj)
		if err != nil {
			return rerender(&sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger})
		}
		mgr.mu.Lock()
		mgr.ui.DirectRoomID = room.ID
		mgr.ui.SelectedRoomID = room.ID
		mgr.ui.CreatingRoom = false
		mgr.mu.Unlock()
		resp := rerender(sdui.ToastBi("已一键创建并进入「"+room.Name+"」", "Created room "+room.Name, sdui.ToneSuccess))
		resp.ClosePopover = true
		resp.OpenPluginTab = &sdui.PluginTabTarget{PluginID: "mycode-agent-bots", Route: "bots", Reload: true}
		resp.RefreshHost = []string{"sidebar"}
		return resp

	case strings.HasPrefix(act, "open_room:"):
		roomID := strings.TrimPrefix(act, "open_room:")
		mgr.mu.Lock()
		mgr.ui.ActiveTab = 0
		mgr.ui.SelectedRoomID = roomID
		mgr.ui.DirectRoomID = ""
		mgr.ui.CreatingRoom = false
		mgr.mu.Unlock()
		resp := rerender(nil)
		resp.OpenPluginTab = &sdui.PluginTabTarget{PluginID: "mycode-agent-bots", Route: "bots", Reload: true}
		return resp

	case act == "switch_tab":
		idx := formInt(ev.FormValues, "bots_active_tab", 0)
		mgr.mu.Lock()
		mgr.ui.ActiveTab = idx
		mgr.mu.Unlock()
		return rerender(nil)

	case act == "settings_switch_tab":
		idx := formInt(ev.FormValues, "bots_settings_tab", 0)
		mgr.mu.Lock()
		mgr.ui.SettingsTab = idx
		mgr.mu.Unlock()
		return rerender(nil)

	// ---- Group Rooms actions ----
	case strings.HasPrefix(act, "select_room:"):
		rid := strings.TrimPrefix(act, "select_room:")
		mgr.mu.Lock()
		mgr.ui.ActiveTab = 0
		mgr.ui.SelectedRoomID = rid
		mgr.ui.CreatingRoom = false
		mgr.ui.ManagingRoomMembers = false
		mgr.mu.Unlock()
		return rerender(nil)

	case act == "new_room_open":
		bots := mgr.ListBots()
		draft := make(map[string]bool)
		for i, b := range bots {
			if i < 3 {
				draft[b.ID] = true
			}
		}
		mgr.mu.Lock()
		mgr.ui.ActiveTab = 0
		mgr.ui.CreatingRoom = true
		mgr.ui.ManagingRoomMembers = false
		mgr.ui.DraftRoomMembers = draft
		mgr.ui.DraftRoomMode = mgr.settings.DefaultRoomMode
		mgr.mu.Unlock()
		return rerender(nil)

	case act == "new_room_cancel":
		mgr.mu.Lock()
		mgr.ui.CreatingRoom = false
		mgr.mu.Unlock()
		return rerender(nil)

	case strings.HasPrefix(act, "toggle_draft_member:"):
		bid := strings.TrimPrefix(act, "toggle_draft_member:")
		mgr.mu.Lock()
		if mgr.ui.DraftRoomMembers == nil {
			mgr.ui.DraftRoomMembers = make(map[string]bool)
		}
		if mgr.ui.DraftRoomMembers[bid] {
			delete(mgr.ui.DraftRoomMembers, bid)
		} else {
			mgr.ui.DraftRoomMembers[bid] = true
		}
		mgr.mu.Unlock()
		return rerender(nil)

	case act == "create_room_submit":
		name := strings.TrimSpace(formString(ev.FormValues, "room_new_name"))
		desc := strings.TrimSpace(formString(ev.FormValues, "room_new_desc"))
		workDir := strings.TrimSpace(formString(ev.FormValues, "room_new_workdir"))
		mode := roomModeFromIndex(formInt(ev.FormValues, "room_new_mode", roomModeIndex(mgr.Settings().DefaultRoomMode)))
		mgr.mu.RLock()
		var memberIDs []string
		for id, on := range mgr.ui.DraftRoomMembers {
			if on {
				memberIDs = append(memberIDs, id)
			}
		}
		mgr.mu.RUnlock()
		room, err := mgr.CreateRoomWithOptions(name, desc, mode, workDir, memberIDs)
		if err != nil {
			return rerender(&sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger})
		}
		mgr.mu.Lock()
		mgr.ui.CreatingRoom = false
		mgr.ui.SelectedRoomID = room.ID
		mgr.mu.Unlock()
		resp := rerender(sdui.ToastBi("已创建群聊「"+room.Name+"」", "Created room "+room.Name, sdui.ToneSuccess))
		resp.RefreshHost = []string{"sidebar"}
		return resp

	case strings.HasPrefix(act, "create_tpl_room:"):
		tplID := strings.TrimPrefix(act, "create_tpl_room:")
		projects := mgr.WorkspaceProjects(ctx)
		defaultProj := ""
		if len(projects) > 0 {
			defaultProj = projects[0]
		}
		room, err := mgr.CreateRoomFromTemplate(ctx, tplID, defaultProj)
		if err != nil {
			return rerender(&sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger})
		}
		resp := rerender(sdui.ToastBi("已一键创建「"+room.Name+"」并预填开场白", "Created room "+room.Name, sdui.ToneSuccess))
		resp.RefreshHost = []string{"sidebar"}
		return resp

	case act == "set_room_mode" || act == "set_room_mode_dd":
		mgr.mu.RLock()
		rid := mgr.ui.SelectedRoomID
		mgr.mu.RUnlock()
		key := "room_mode_" + rid
		if act == "set_room_mode_dd" {
			key = "room_mode_dd_" + rid
		}
		idx := formInt(ev.FormValues, key, 0)
		mode := roomModeFromIndex(idx)
		if err := mgr.SetRoomMode(rid, mode); err != nil {
			return rerender(&sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger})
		}
		return rerender(sdui.ToastBi("已切换为「"+roomModeShort(mode)["zh-Hans"]+"」模式", "Switched room mode", sdui.ToneAccent))

	case act == "set_room_workspace_dd":
		mgr.mu.RLock()
		rid := mgr.ui.SelectedRoomID
		mgr.mu.RUnlock()
		room, ok := mgr.GetRoom(rid)
		if !ok {
			return rerender(nil)
		}
		projects, _ := mgr.WorkspaceSnapshotData(ctx)
		_, vals, _ := roomWorkspaceOptions(room, projects)
		idx := formInt(ev.FormValues, "room_ws_dd_"+rid, 0)
		proj := ""
		if idx >= 0 && idx < len(vals) {
			proj = vals[idx]
		}
		if err := mgr.SetRoomWorkDir(rid, proj); err != nil {
			return rerender(&sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger})
		}
		if proj == "" {
			return rerender(sdui.ToastBi("房间已切换为轻量快速会话", "Switched room to quick chat", sdui.ToneNeutral))
		}
		return rerender(sdui.ToastBi("已绑定工作区："+proj, "Bound workspace: "+proj, sdui.ToneAccent))

	case strings.HasPrefix(act, "set_room_workspace:"):
		proj := strings.TrimPrefix(act, "set_room_workspace:")
		mgr.mu.RLock()
		rid := mgr.ui.SelectedRoomID
		mgr.mu.RUnlock()
		if err := mgr.SetRoomWorkDir(rid, proj); err != nil {
			return rerender(&sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger})
		}
		if proj == "" {
			return rerender(sdui.ToastBi("房间已设为无项目（快速会话）", "Cleared room workspace binding", sdui.ToneNeutral))
		}
		return rerender(sdui.ToastBi("已绑定工作区："+proj, "Bound workspace: "+proj, sdui.ToneAccent))

	case strings.HasPrefix(act, "fill_room_prompt:"):
		idxStr := strings.TrimPrefix(act, "fill_room_prompt:")
		idx, err := strconv.Atoi(idxStr)
		if err != nil {
			return rerender(nil)
		}
		mgr.mu.RLock()
		rid := mgr.ui.SelectedRoomID
		mgr.mu.RUnlock()
		room, ok := mgr.GetRoom(rid)
		if !ok {
			return rerender(nil)
		}
		bots := mgr.ListBots()
		botByID := make(map[string]BotPersona, len(bots))
		for _, b := range bots {
			botByID[b.ID] = b
		}
		members := make([]BotPersona, 0, len(room.MemberIDs))
		for _, mid := range room.MemberIDs {
			if b, found := botByID[mid]; found {
				members = append(members, b)
			}
		}
		prompts := roomStarterPrompts(room, members)
		if idx < 0 || idx >= len(prompts) {
			return rerender(nil)
		}
		mgr.mu.Lock()
		mgr.ui.RoomInputSeed = prompts[idx].TextZH
		mgr.ui.RoomInputNonce++
		mgr.mu.Unlock()
		return rerender(nil)

	case act == "toggle_manage_members":
		mgr.mu.Lock()
		mgr.ui.ManagingRoomMembers = !mgr.ui.ManagingRoomMembers
		mgr.mu.Unlock()
		return rerender(nil)

	case strings.HasPrefix(act, "toggle_room_member:"):
		bid := strings.TrimPrefix(act, "toggle_room_member:")
		mgr.mu.RLock()
		rid := mgr.ui.SelectedRoomID
		mgr.mu.RUnlock()
		added, err := mgr.ToggleRoomMember(rid, bid)
		if err != nil {
			return rerender(&sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneWarning})
		}
		if added {
			return rerender(sdui.ToastBi("已将成员加入当前房间", "Added member to room", sdui.ToneSuccess))
		}
		return rerender(sdui.ToastBi("已移出该成员", "Removed member from room", sdui.ToneNeutral))

	case strings.HasPrefix(act, "insert_mention:"):
		handle := strings.TrimPrefix(act, "insert_mention:")
		mgr.mu.Lock()
		rid := mgr.ui.SelectedRoomID
		curKey := fmt.Sprintf("room_msg_%s_%d", rid, mgr.ui.RoomInputNonce)
		curText := strings.TrimSpace(formString(ev.FormValues, curKey))
		tag := "@" + handle
		if !strings.Contains(curText, tag) {
			if curText == "" {
				mgr.ui.RoomInputSeed = tag + " "
			} else {
				mgr.ui.RoomInputSeed = curText + " " + tag + " "
			}
			mgr.ui.RoomInputNonce++
		}
		mgr.mu.Unlock()
		return rerender(nil)

	case act == "send_room_message":
		mgr.mu.RLock()
		rid := mgr.ui.SelectedRoomID
		curKey := fmt.Sprintf("room_msg_%s_%d", rid, mgr.ui.RoomInputNonce)
		mgr.mu.RUnlock()
		text := strings.TrimSpace(formString(ev.FormValues, curKey))
		if text == "" {
			return rerender(sdui.ToastBi("请输入要发送给群聊的问题或指令", "Enter a message to send", sdui.ToneWarning))
		}
		if err := mgr.StartRoomTurnAsync(rid, text); err != nil {
			return rerender(&sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger})
		}
		mgr.mu.Lock()
		mgr.ui.RoomInputSeed = ""
		mgr.ui.RoomInputNonce++
		mgr.mu.Unlock()
		return rerender(sdui.ToastBi("已向房间派发讨论任务", "Dispatched prompt to room", sdui.ToneAccent))

	case act == "stop_room":
		mgr.mu.RLock()
		rid := mgr.ui.SelectedRoomID
		mgr.mu.RUnlock()
		if mgr.StopRoom(rid) {
			return rerender(sdui.ToastBi("已停止本轮多角色接力", "Stopped room orchestration", sdui.ToneWarning))
		}
		return rerender(nil)

	case act == "clear_room":
		mgr.mu.RLock()
		rid := mgr.ui.SelectedRoomID
		mgr.mu.RUnlock()
		if mgr.ClearRoomMessages(rid) {
			return rerender(sdui.ToastBi("已清空房间对话记录", "Cleared room transcript", sdui.ToneNeutral))
		}
		return rerender(nil)

	case act == "delete_room":
		mgr.mu.RLock()
		rid := mgr.ui.SelectedRoomID
		mgr.mu.RUnlock()
		if mgr.DeleteRoom(rid) {
			mgr.mu.Lock()
			if mgr.ui.DirectRoomID == rid {
				mgr.ui.DirectRoomID = ""
			}
			mgr.mu.Unlock()
			resp := rerender(sdui.ToastBi("已删除协作房间", "Deleted room", sdui.ToneNeutral))
			resp.RefreshHost = []string{"sidebar"}
			return resp
		}
		return rerender(nil)

	// ---- Persona Directory actions ----
	case strings.HasPrefix(act, "select_bot:"):
		bid := strings.TrimPrefix(act, "select_bot:")
		mgr.mu.Lock()
		mgr.ui.ActiveTab = 1
		mgr.ui.SelectedBotID = bid
		mgr.ui.CreatingBot = false
		mgr.ui.EditingBotID = ""
		mgr.mu.Unlock()
		return rerender(nil)

	case act == "search_bots":
		mgr.mu.Lock()
		mgr.ui.BotSearch = strings.TrimSpace(formString(ev.FormValues, "bots_search"))
		mgr.mu.Unlock()
		return rerender(nil)

	case act == "new_bot_open":
		enabledAgents := mgr.EnabledAgents(ctx)
		defProv := ""
		if len(enabledAgents) > 0 {
			defProv = enabledAgents[0].ID
		}
		mgr.mu.Lock()
		mgr.ui.ActiveTab = 1
		mgr.ui.CreatingBot = true
		mgr.ui.EditingBotID = ""
		mgr.ui.DraftBotProvider = defProv
		mgr.ui.DraftBotModel = ""
		mgr.mu.Unlock()
		return rerender(nil)

	case act == "edit_bot_open":
		mgr.mu.RLock()
		selID := mgr.ui.SelectedBotID
		mgr.mu.RUnlock()
		var curProv, curModel string
		if cur, ok := mgr.FindByHandleOrID(selID); ok {
			curProv = cur.Provider
			curModel = cur.Model
		}
		mgr.mu.Lock()
		mgr.ui.ActiveTab = 1
		mgr.ui.CreatingBot = false
		mgr.ui.EditingBotID = selID
		mgr.ui.DraftBotProvider = curProv
		mgr.ui.DraftBotModel = curModel
		mgr.mu.Unlock()
		return rerender(nil)

	case act == "bot_form_provider_change":
		enabledAgents := mgr.EnabledAgents(ctx)
		mgr.mu.RLock()
		editingID := mgr.ui.EditingBotID
		prevProv := mgr.ui.DraftBotProvider
		mgr.mu.RUnlock()
		pfx, sfx := "bot_form_", ""
		includeUnenabled := false
		if editingID != "" {
			pfx = "bot_edit_"
			sfx = "_" + editingID
			includeUnenabled = true
		}
		agentIDs, _, _ := buildAgentSelectOptions(enabledAgents, prevProv, includeUnenabled)
		idx := formInt(ev.FormValues, pfx+"provider"+sfx, 0)
		if idx >= 0 && idx < len(agentIDs) {
			nextProv := agentIDs[idx]
			mgr.mu.Lock()
			if !strings.EqualFold(mgr.ui.DraftBotProvider, nextProv) {
				mgr.ui.DraftBotProvider = nextProv
				mgr.ui.DraftBotModel = ""
			}
			mgr.mu.Unlock()
		}
		return rerender(nil)

	case act == "bot_form_model_change":
		enabledAgents := mgr.EnabledAgents(ctx)
		mgr.mu.RLock()
		editingID := mgr.ui.EditingBotID
		curProv := mgr.ui.DraftBotProvider
		curMod := mgr.ui.DraftBotModel
		mgr.mu.RUnlock()
		pfx, sfx := "bot_form_", ""
		if editingID != "" {
			pfx = "bot_edit_"
			sfx = "_" + editingID
		}
		modelIDs, _, _ := buildModelDropdownOptions(enabledAgents, curProv, curMod, sdui.Bi("跟随 Agent 默认模型", "Follow Agent Default"))
		idx := formInt(ev.FormValues, pfx+"model_"+curProv+sfx, 0)
		if idx >= 0 && idx < len(modelIDs) {
			mgr.mu.Lock()
			mgr.ui.DraftBotModel = modelIDs[idx]
			mgr.mu.Unlock()
		}
		return rerender(nil)

	case act == "bot_form_cancel":
		mgr.mu.Lock()
		mgr.ui.CreatingBot = false
		mgr.ui.EditingBotID = ""
		mgr.ui.DraftBotProvider = ""
		mgr.ui.DraftBotModel = ""
		mgr.mu.Unlock()
		return rerender(nil)

	case act == "create_bot":
		// Supports both legacy flat keys (name/handle/provider/system_prompt) and v2 form keys.
		enabledAgents := mgr.EnabledAgents(ctx)
		mgr.mu.RLock()
		draftProv := mgr.ui.DraftBotProvider
		draftMod := mgr.ui.DraftBotModel
		mgr.mu.RUnlock()
		name := firstNonEmpty(formString(ev.FormValues, "bot_form_name"), formString(ev.FormValues, "name"))
		handle := firstNonEmpty(formString(ev.FormValues, "bot_form_handle"), formString(ev.FormValues, "handle"))
		avatar := formString(ev.FormValues, "bot_form_avatar")
		tag := formString(ev.FormValues, "bot_form_tag")
		workDir := formString(ev.FormValues, "bot_form_workdir")
		prompt := firstNonEmpty(formString(ev.FormValues, "bot_form_prompt"), formString(ev.FormValues, "system_prompt"))
		provider := formString(ev.FormValues, "provider")
		agentIDs, _, _ := buildAgentSelectOptions(enabledAgents, draftProv, false)
		if provider == "" {
			if idx := formInt(ev.FormValues, "bot_form_provider", -1); idx >= 0 && idx < len(agentIDs) {
				provider = agentIDs[idx]
			}
		}
		if provider == "" {
			provider = draftProv
		}
		if provider == "" && len(agentIDs) > 0 {
			provider = agentIDs[0]
		}
		model := formString(ev.FormValues, "bot_form_model")
		if model == "" {
			modelIDs, _, _ := buildModelDropdownOptions(enabledAgents, provider, draftMod, sdui.Bi("跟随 Agent 默认模型", "Follow Agent Default"))
			if idx := formInt(ev.FormValues, "bot_form_model_"+provider, -1); idx >= 0 && idx < len(modelIDs) {
				model = modelIDs[idx]
			} else {
				model = draftMod
			}
		}
		created, err := mgr.CreateBot(BotPersona{
			Name:         name,
			Handle:       handle,
			Avatar:       avatar,
			Tag:          tag,
			Provider:     provider,
			Model:        model,
			WorkDir:      workDir,
			SystemPrompt: prompt,
		})
		if err != nil {
			return rerender(&sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger})
		}
		mgr.mu.Lock()
		mgr.ui.CreatingBot = false
		mgr.ui.EditingBotID = ""
		mgr.ui.DraftBotProvider = ""
		mgr.ui.DraftBotModel = ""
		mgr.ui.SelectedBotID = created.ID
		mgr.mu.Unlock()
		return rerender(sdui.ToastBi("已创建角色 @"+created.Handle, "Created bot @"+created.Handle, sdui.ToneSuccess))

	case act == "save_bot_edit":
		enabledAgents := mgr.EnabledAgents(ctx)
		mgr.mu.RLock()
		bid := mgr.ui.EditingBotID
		draftProv := mgr.ui.DraftBotProvider
		draftMod := mgr.ui.DraftBotModel
		mgr.mu.RUnlock()
		sfx := "_" + bid
		name := formString(ev.FormValues, "bot_edit_name"+sfx)
		handle := formString(ev.FormValues, "bot_edit_handle"+sfx)
		avatar := formString(ev.FormValues, "bot_edit_avatar"+sfx)
		tag := formString(ev.FormValues, "bot_edit_tag"+sfx)
		workDir := formString(ev.FormValues, "bot_edit_workdir"+sfx)
		prompt := formString(ev.FormValues, "bot_edit_prompt"+sfx)
		agentIDs, _, _ := buildAgentSelectOptions(enabledAgents, draftProv, true)
		provider := draftProv
		if idx := formInt(ev.FormValues, "bot_edit_provider"+sfx, -1); idx >= 0 && idx < len(agentIDs) {
			provider = agentIDs[idx]
		}
		modelIDs, _, _ := buildModelDropdownOptions(enabledAgents, provider, draftMod, sdui.Bi("跟随 Agent 默认模型", "Follow Agent Default"))
		model := draftMod
		if idx := formInt(ev.FormValues, "bot_edit_model_"+provider+sfx, -1); idx >= 0 && idx < len(modelIDs) {
			model = modelIDs[idx]
		} else if rawMod := formString(ev.FormValues, "bot_edit_model"+sfx); rawMod != "" {
			model = rawMod
		}
		updated, err := mgr.UpdateBot(bid, BotPersona{
			Name:         name,
			Handle:       handle,
			Avatar:       avatar,
			Tag:          tag,
			Provider:     provider,
			Model:        model,
			WorkDir:      workDir,
			SystemPrompt: prompt,
		})
		if err != nil {
			return rerender(&sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger})
		}
		mgr.mu.Lock()
		mgr.ui.EditingBotID = ""
		mgr.ui.DraftBotProvider = ""
		mgr.ui.DraftBotModel = ""
		mgr.ui.SelectedBotID = updated.ID
		mgr.mu.Unlock()
		return rerender(sdui.ToastBi("已保存角色 @"+updated.Handle+" 的修改", "Updated bot @"+updated.Handle, sdui.ToneSuccess))

	case act == "duplicate_bot":
		mgr.mu.RLock()
		bid := mgr.ui.SelectedBotID
		mgr.mu.RUnlock()
		dup, err := mgr.DuplicateBot(bid)
		if err != nil {
			return rerender(&sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger})
		}
		return rerender(sdui.ToastBi("已复制角色 @"+dup.Handle, "Duplicated bot @"+dup.Handle, sdui.ToneSuccess))

	case act == "delete_bot":
		mgr.mu.RLock()
		bid := mgr.ui.SelectedBotID
		mgr.mu.RUnlock()
		if mgr.DeleteBot(bid) {
			return rerender(sdui.ToastBi("已删除该角色", "Deleted persona bot", sdui.ToneNeutral))
		}
		return rerender(nil)

	case act == "rotate_bot_topic":
		mgr.mu.RLock()
		bid := mgr.ui.SelectedBotID
		mgr.mu.RUnlock()
		_, seq, err := mgr.RotateBotTopic(bid, "manual_rotation")
		if err != nil {
			return rerender(&sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger})
		}
		return rerender(sdui.ToastBi(fmt.Sprintf("已归档旧话题并开启 Topic #%d", seq), fmt.Sprintf("Archived topic; started Topic #%d", seq), sdui.ToneSuccess))

	case strings.HasPrefix(act, "start_blank_1on1:") || strings.HasPrefix(act, "launch_bot_1on1:"):
		bid := strings.TrimPrefix(act, "start_blank_1on1:")
		bid = strings.TrimPrefix(bid, "launch_bot_1on1:")
		target, err := mgr.BuildNewSessionTarget(bid)
		if err != nil {
			return rerender(&sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger})
		}
		resp := rerender(nil)
		resp.ClosePopover = true
		resp.OpenNewSession = target
		return resp

	case strings.HasPrefix(act, "add_bot_template:"):
		handle := strings.TrimPrefix(act, "add_bot_template:")
		for _, tpl := range extraBotTemplates {
			if tpl.Handle == handle {
				created, err := mgr.CreateBot(BotPersona{
					Handle:       tpl.Handle,
					Name:         tpl.Name,
					Avatar:       tpl.Avatar,
					Tag:          tpl.Tag,
					Provider:     tpl.Provider,
					Model:        tpl.Model,
					SystemPrompt: tpl.SystemPrompt,
				})
				if err != nil {
					return rerender(&sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneWarning})
				}
				return rerender(sdui.ToastBi("已添加预置角色 @"+created.Handle, "Added preset @"+created.Handle, sdui.ToneSuccess))
			}
		}
		return rerender(nil)

	case act == "restore_default_bots":
		added := mgr.RestoreDefaultBots(ctx)
		if added == 0 {
			return rerender(sdui.ToastBi("所有内置角色均已存在", "All built-in bots are already present", sdui.ToneNeutral))
		}
		return rerender(sdui.ToastBi(fmt.Sprintf("已恢复 %d 个内置角色", added), fmt.Sprintf("Restored %d built-in bots", added), sdui.ToneSuccess))

	// ---- Topic Archives actions ----
	case strings.HasPrefix(act, "filter_archive_bot:"):
		bid := strings.TrimPrefix(act, "filter_archive_bot:")
		mgr.mu.Lock()
		mgr.ui.ArchiveBotFilter = bid
		mgr.mu.Unlock()
		return rerender(nil)

	case act == "search_archive":
		mgr.mu.Lock()
		mgr.ui.ArchiveQuery = strings.TrimSpace(formString(ev.FormValues, "archive_search"))
		mgr.mu.Unlock()
		return rerender(nil)

	// ---- Settings actions ----
	case act == "save_settings_guardrails":
		cur := mgr.Settings()
		cur.MaxBotHops = formInt(ev.FormValues, "max_bot_hops", cur.MaxBotHops)
		cur.DefaultRoomMode = roomModeFromIndex(formInt(ev.FormValues, "default_room_mode_idx", roomModeIndex(cur.DefaultRoomMode)))
		if idx := formInt(ev.FormValues, "turn_timeout_idx", -1); idx >= 0 && idx < len(turnTimeoutOptions) {
			cur.TurnTimeoutSec = turnTimeoutOptions[idx]
		}
		if idx := formInt(ev.FormValues, "room_history_idx", -1); idx >= 0 && idx < len(roomHistoryOptions) {
			cur.RoomHistoryLimit = roomHistoryOptions[idx]
		}
		cur.AllowPass = formBool(ev.FormValues, "allow_pass", cur.AllowPass)
		cur.NotifyOnRoomComplete = formBool(ev.FormValues, "notify_on_room_complete", cur.NotifyOnRoomComplete)
		mgr.UpdateSettings(ctx, cur)
		return rerender(sdui.ToastBi("已保存协作护栏与执行策略", "Saved collaboration settings", sdui.ToneSuccess))

	case act == "save_settings_preferences":
		cur := mgr.Settings()
		if idx := formInt(ev.FormValues, "reply_lang_idx", -1); idx >= 0 && idx < len(replyLangOptions) {
			cur.ReplyLanguage = replyLangOptions[idx]
		}
		if idx := formInt(ev.FormValues, "workspace_policy_idx", -1); idx >= 0 && idx < len(wsPolicyOptions) {
			cur.OneOnOneWorkspacePolicy = wsPolicyOptions[idx]
		}
		cur.ShowInSidebar = formBool(ev.FormValues, "show_in_sidebar", cur.ShowInSidebar)
		cur.ShowRoomsInSidebar = formBool(ev.FormValues, "show_rooms_in_sidebar", cur.ShowRoomsInSidebar)
		mgr.UpdateSettings(ctx, cur)
		resp := rerender(sdui.ToastBi("已保存全局默认偏好与侧边栏设置", "Saved global & sidebar preferences", sdui.ToneSuccess))
		resp.RefreshHost = []string{"sidebar"}
		return resp

	case act == "save_settings_rotation":
		cur := mgr.Settings()
		cur.AutoRotateEnabled = formBool(ev.FormValues, "auto_rotate_enabled", cur.AutoRotateEnabled)
		cur.MaxTopicTurns = formInt(ev.FormValues, "max_topic_turns", cur.MaxTopicTurns)
		cur.MaxTopicTokens = formInt(ev.FormValues, "max_topic_tokens", cur.MaxTopicTokens)
		cur.TopicIdleHours = formInt(ev.FormValues, "topic_idle_hours", cur.TopicIdleHours)
		cur.CarryArchiveSummary = formBool(ev.FormValues, "carry_archive_summary", cur.CarryArchiveSummary)
		mgr.UpdateSettings(ctx, cur)
		return rerender(sdui.ToastBi("已保存 1v1 话题轮换策略", "Saved topic rotation policy", sdui.ToneSuccess))

	case act == "save_settings_storage":
		cur := mgr.Settings()
		cur.MaxRoomMessages = formInt(ev.FormValues, "max_room_messages", cur.MaxRoomMessages)
		cur.MaxArchivedTopics = formInt(ev.FormValues, "max_archived_topics", cur.MaxArchivedTopics)
		mgr.mu.Lock()
		mgr.ui.ConfirmClearArchives = false
		mgr.mu.Unlock()
		mgr.UpdateSettings(ctx, cur)
		return rerender(sdui.ToastBi("已保存历史保留上限", "Saved retention limits", sdui.ToneSuccess))

	case act == "clear_all_archives":
		mgr.mu.Lock()
		armed := mgr.ui.ConfirmClearArchives
		if !armed {
			mgr.ui.ConfirmClearArchives = true
			mgr.mu.Unlock()
			return rerender(sdui.ToastBi("再次点击按钮将清空全部历史归档", "Click again to confirm clearing all archives", sdui.ToneWarning))
		}
		mgr.ui.ConfirmClearArchives = false
		mgr.mu.Unlock()
		n := mgr.ClearAllArchives(ctx)
		return rerender(sdui.ToastBi(fmt.Sprintf("已清空 %d 份历史话题归档", n), fmt.Sprintf("Cleared %d archived topics", n), sdui.ToneNeutral))

	case act == "bulk_agent_provider_change":
		enabledAgents := mgr.EnabledAgents(ctx)
		mgr.mu.RLock()
		prev := mgr.ui.BulkAgentProvider
		mgr.mu.RUnlock()
		agentIDs, _, _ := buildAgentSelectOptions(enabledAgents, prev, false)
		idx := formInt(ev.FormValues, "bulk_agent_provider", 0)
		if idx >= 0 && idx < len(agentIDs) {
			nextProv := agentIDs[idx]
			mgr.mu.Lock()
			if !strings.EqualFold(mgr.ui.BulkAgentProvider, nextProv) {
				mgr.ui.BulkAgentProvider = nextProv
				mgr.ui.BulkAgentModel = ""
			}
			mgr.mu.Unlock()
		}
		return rerender(nil)

	case act == "bulk_agent_model_change":
		enabledAgents := mgr.EnabledAgents(ctx)
		mgr.mu.RLock()
		curProv := mgr.ui.BulkAgentProvider
		curMod := mgr.ui.BulkAgentModel
		mgr.mu.RUnlock()
		if curProv == "" && len(enabledAgents) > 0 {
			curProv = enabledAgents[0].ID
		}
		modelIDs, _, _ := buildModelDropdownOptions(enabledAgents, curProv, curMod, sdui.Bi("保留原模型 / 跟随 Agent 默认", "Keep Current / Follow Agent Default"))
		idx := formInt(ev.FormValues, "bulk_agent_model_"+curProv, 0)
		if idx >= 0 && idx < len(modelIDs) {
			mgr.mu.Lock()
			mgr.ui.BulkAgentModel = modelIDs[idx]
			mgr.mu.Unlock()
		}
		return rerender(nil)

	case act == "bulk_apply_agent":
		enabledAgents := mgr.EnabledAgents(ctx)
		mgr.mu.RLock()
		curProv := mgr.ui.BulkAgentProvider
		curMod := mgr.ui.BulkAgentModel
		mgr.mu.RUnlock()
		agentIDs, _, _ := buildAgentSelectOptions(enabledAgents, curProv, false)
		if len(agentIDs) == 0 {
			return rerender(sdui.ToastBi("本机暂无已启用的编码 Agent", "No locally enabled agents available", sdui.ToneWarning))
		}
		idx := formInt(ev.FormValues, "bulk_agent_provider", -1)
		prov := curProv
		if idx >= 0 && idx < len(agentIDs) {
			prov = agentIDs[idx]
		}
		if prov == "" {
			prov = agentIDs[0]
		}
		modelIDs, _, _ := buildModelDropdownOptions(enabledAgents, prov, curMod, sdui.Bi("保留原模型 / 跟随 Agent 默认", "Keep Current / Follow Agent Default"))
		mod := curMod
		if midx := formInt(ev.FormValues, "bulk_agent_model_"+prov, -1); midx >= 0 && midx < len(modelIDs) {
			mod = modelIDs[midx]
		}
		cnt, err := mgr.BulkApplyAgent(ctx, prov, mod)
		if err != nil {
			return rerender(&sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger})
		}
		return rerender(sdui.ToastBi(fmt.Sprintf("已将 %d 位角色统一切换为 %s", cnt, prov), fmt.Sprintf("Updated %d roles to %s", cnt, prov), sdui.ToneSuccess))

	case act == "add_all_extra_templates":
		added := mgr.AddAllExtraTemplates(ctx)
		if added == 0 {
			return rerender(sdui.ToastBi("全部扩展角色均已存在", "All extra presets already exist", sdui.ToneNeutral))
		}
		return rerender(sdui.ToastBi(fmt.Sprintf("已补充 %d 个扩展角色", added), fmt.Sprintf("Added %d extra roles", added), sdui.ToneSuccess))

	case strings.HasPrefix(act, "settings_edit_bot:"):
		bid := strings.TrimPrefix(act, "settings_edit_bot:")
		var curProv, curModel string
		if cur, ok := mgr.FindByHandleOrID(bid); ok {
			curProv = cur.Provider
			curModel = cur.Model
		}
		mgr.mu.Lock()
		mgr.ui.DirectRoomID = ""
		mgr.ui.ActiveTab = 1
		mgr.ui.CreatingBot = false
		mgr.ui.EditingBotID = bid
		mgr.ui.SelectedBotID = bid
		mgr.ui.DraftBotProvider = curProv
		mgr.ui.DraftBotModel = curModel
		mgr.mu.Unlock()
		resp := rerender(nil)
		resp.OpenPluginTab = &sdui.PluginTabTarget{PluginID: "mycode-agent-bots", Route: "bots", Reload: true}
		return resp

	case act == "export_bots_json":
		raw, err := mgr.ExportBotsJSON()
		if err != nil {
			return rerender(&sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger})
		}
		resp := rerender(sdui.ToastBi("已复制全部角色配置 JSON 到剪贴板", "Copied roles JSON bundle to clipboard", sdui.ToneSuccess))
		resp.CopyText = raw
		return resp

	case act == "import_bots_json":
		raw := formString(ev.FormValues, "import_bots_json")
		added, skipped, err := mgr.ImportBotsJSON(ctx, raw)
		if err != nil {
			return rerender(&sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger})
		}
		return rerender(sdui.ToastBi(fmt.Sprintf("导入完成：新增 %d 位角色，跳过 %d 个已存在项", added, skipped), fmt.Sprintf("Imported %d roles (%d skipped)", added, skipped), sdui.ToneSuccess))

	case act == "test_remote_connection":
		cur := mgr.Settings()
		if u := strings.TrimSpace(formString(ev.FormValues, "mycode_server_url")); u != "" {
			cur.ServerURL = u
		}
		if tok := strings.TrimSpace(formString(ev.FormValues, "mycode_token")); tok != "" {
			cur.Token = tok
		}
		mgr.UpdateSettings(ctx, cur)
		dur, err := mgr.TestRemoteConnection(ctx)
		mgr.mu.Lock()
		if err != nil {
			mgr.ui.RemoteTestStatus = fmt.Sprintf("连接失败：%v", err)
			mgr.ui.RemoteTestTone = sdui.ToneDanger
		} else {
			mgr.ui.RemoteTestStatus = fmt.Sprintf("远程服务在线 · 响应 %dms", max(1, dur.Milliseconds()))
			mgr.ui.RemoteTestTone = sdui.ToneSuccess
		}
		mgr.mu.Unlock()
		if err != nil {
			return rerender(sdui.ToastBi("远程连接测试失败", "Remote connection failed", sdui.ToneDanger))
		}
		return rerender(sdui.ToastBi(fmt.Sprintf("远程服务连通正常（%dms）", max(1, dur.Milliseconds())), "Remote server reachable", sdui.ToneSuccess))

	case act == "save_settings_remote":
		cur := mgr.Settings()
		cur.ServerURL = strings.TrimSpace(formString(ev.FormValues, "mycode_server_url"))
		cur.Token = strings.TrimSpace(formString(ev.FormValues, "mycode_token"))
		mgr.UpdateSettings(ctx, cur)
		return rerender(sdui.ToastBi("已保存远程连接配置", "Saved remote server configuration", sdui.ToneSuccess))

	default:
		return rerender(nil)
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

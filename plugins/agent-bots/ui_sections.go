package main

import (
	"fmt"
	"strings"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

func renderGroupRoomsTab(mgr *botManager, bots []BotPersona, rooms []GroupRoom, projects []string, uiSt UIState) sdui.UINode {
	botByID := make(map[string]BotPersona, len(bots))
	for _, b := range bots {
		botByID[b.ID] = b
	}

	// ---- Left Rail: Room Directory + Quick Scenario Templates ----
	var roomItems []sdui.UINode
	for _, r := range rooms {
		dot := "neutral"
		meta := sdui.Bi(fmt.Sprintf("%d人 · %d条", len(r.MemberIDs), len(r.Messages)), fmt.Sprintf("%d · %d", len(r.MemberIDs), len(r.Messages)))
		if r.Running {
			dot = "success"
			meta = sdui.Bi("运行中", "Live")
		}
		roomItems = append(roomItems, sdui.UINode{
			ID:       "bots-room-item-" + r.ID,
			Kind:     sdui.NodeListItem,
			ActionID: "select_room:" + r.ID,
			Props: map[string]any{
				"variant":    "channel_pill",
				"title":      r.Name,
				"subtitle":   roomModeShort(r.Mode),
				"meta":       meta,
				"meta_badge": r.Running,
				"dot_tone":   dot,
				"selected":   !uiSt.CreatingRoom && r.ID == uiSt.SelectedRoomID,
				"icon":       "users",
			},
		})
	}
	if len(roomItems) == 0 {
		roomItems = append(roomItems, sdui.TextL("bots-room-none", sdui.Bi("暂无群聊房间，点击下方模板或「新建群聊」开始。", "No rooms yet. Create one or pick a preset below."), 12, "regular", true, sdui.ToneNeutral))
	}

	var tplCards []sdui.UINode
	for _, tpl := range builtInRoomTemplates {
		tplCards = append(tplCards, sdui.UINode{
			ID:   "bots-tpl-room-" + tpl.ID,
			Kind: sdui.NodeCard,
			Props: map[string]any{
				"variant": "quiet",
				"padding": 11,
				"gap":     6,
			},
			Children: []sdui.UINode{
				sdui.Row("bots-tpl-hdr-"+tpl.ID, 6, "space-between", "center",
					sdui.TextL("bots-tpl-name-"+tpl.ID, sdui.Bi(tpl.NameZH, tpl.NameEN), 12.5, "medium", false, sdui.ToneNeutral),
					sdui.BadgeL("bots-tpl-mode-"+tpl.ID, roomModeShort(tpl.Mode), sdui.ToneNeutral),
				),
				sdui.TextL("bots-tpl-desc-"+tpl.ID, sdui.Bi(tpl.DescZH, tpl.DescEN), 11.5, "regular", true, sdui.ToneNeutral),
				sdui.TextL("bots-tpl-mem-"+tpl.ID, "@"+strings.Join(tpl.MemberHandles, " @"), 11, "regular", true, sdui.ToneNeutral),
				sdui.Row("bots-tpl-act-"+tpl.ID, 6, "end", "center",
					iconButton("bots-tpl-btn-"+tpl.ID, sdui.Bi("一键创建", "Quick Create"), "subtle", "plus", "create_tpl_room:"+tpl.ID, false),
				),
			},
		})
	}

	leftRail := sdui.Column(
		"bots-rooms-left",
		12,
		sdui.CardL(
			"bots-rooms-list-card",
			sdui.Bi("群聊列表", "Rooms"),
			nil,
			fmt.Sprintf("%d", len(rooms)),
			sdui.ToneNeutral,
			roomItems...,
		),
		sdui.Column(
			"bots-room-tpls-sec",
			8,
			sdui.TextL("bots-room-tpls-lbl", sdui.Bi("场景模板（一键开箱）", "Quick Scenario Presets"), 11.5, "medium", true, sdui.ToneNeutral),
			sdui.Column("bots-room-tpls-list", 8, tplCards...),
		),
	)

	// ---- Right Main Pane ----
	var rightPane sdui.UINode
	if uiSt.CreatingRoom {
		rightPane = renderCreateRoomPane(bots, projects, uiSt)
	} else if room, ok := mgr.GetRoom(uiSt.SelectedRoomID); ok {
		rightPane = renderRoomWorkspace(mgr, room, bots, botByID, projects, uiSt, false)
	} else {
		rightPane = sdui.CardL(
			"bots-room-empty-card",
			nil, nil, nil, sdui.ToneNeutral,
			sdui.EmptyState(
				"bots-room-empty",
				sdui.Bi("选择一个协作群聊或快速创建", "Select or Create a Group Room"),
				sdui.Bi("一个房间可邀请 2–6 位专职角色，按 @提及路由、并发圆桌或顺序流水线模式协同完成复杂设计与审查任务。", "Invite 2–6 specialist bots to collaborate via @mention routing, parallel roundtable, or sequential pipeline."),
				iconButton("bots-room-empty-new", sdui.Bi("新建协作群聊", "Create Room"), "primary", "plus", "new_room_open", false),
				iconButton("bots-room-empty-tpl", sdui.Bi("一键启动架构评审会", "Start Architecture Council"), "secondary", "sparkles", "create_tpl_room:arch-council", false),
			),
		)
	}

	return sdui.UINode{
		ID:   "bots-rooms-split",
		Kind: sdui.NodeSplitPane,
		Props: map[string]any{
			"left_width": 286,
			"gap":        14,
		},
		Children: []sdui.UINode{leftRail, rightPane},
	}
}

func renderCreateRoomPane(bots []BotPersona, projects []string, uiSt UIState) sdui.UINode {
	selectedCount := 0
	var memberPills []sdui.UINode
	for _, b := range bots {
		active := uiSt.DraftRoomMembers[b.ID]
		if active {
			selectedCount++
		}
		memberPills = append(memberPills, sdui.PillButton(
			"bots-draft-mem-"+b.ID,
			fmt.Sprintf("%s (@%s)", b.Name, b.Handle),
			"toggle_draft_member:"+b.ID,
			active,
			botToneForHandle(b.Handle),
		))
	}

	countTone := sdui.ToneSuccess
	if selectedCount < MinRoomMembers || selectedCount > MaxRoomMembers {
		countTone = sdui.ToneWarning
	}

	defaultProj := ""
	if len(projects) > 0 {
		defaultProj = projects[0]
	}

	return sdui.CardL(
		"bots-create-room-card",
		sdui.Bi("新建多角色协作群聊", "Create Multi-Bot Group Room"),
		sdui.Bi("挑选 2–6 位擅长不同领域的角色并设定协作模式，创建后即可直接开始群聊讨论", "Pick 2–6 specialist personas and choose how they collaborate"),
		sdui.Bi(fmt.Sprintf("已选 %d / %d–%d 人", selectedCount, MinRoomMembers, MaxRoomMembers), fmt.Sprintf("%d selected (2–6)", selectedCount)),
		countTone,
		sdui.Grid("bots-new-room-grid", 2, 12,
			sdui.InputL("bots-new-room-name", "room_new_name", sdui.Bi("房间名称（必填）", "Room Name (Required)"), sdui.Bi("例如：支付模块重构评审组", "Payment Refactor Council"), ""),
			sdui.UINode{
				ID:      "bots-new-room-wd",
				Kind:    sdui.NodeInput,
				BindKey: "room_new_workdir",
				Props: map[string]any{
					"label":       sdui.Bi("绑定工作区项目（可选）", "Bound Workspace Project (Optional)"),
					"placeholder": sdui.Bi("项目名或目录路径，留空使用快速会话", "Project name or folder path"),
					"value":       defaultProj,
					"picker":      "folder",
				},
			},
		),
		sdui.InputL("bots-new-room-desc", "room_new_desc", sdui.Bi("房间目标与背景说明（可选）", "Room Goal (Optional)"), sdui.Bi("例如：负责评估架构边界、并发安全与测试方案", "Coordinate architecture, security audit, and test plan"), ""),
		sdui.Select(
			"bots-new-room-mode",
			"room_new_mode",
			sdui.Bi("协作模式", "Collaboration Mode"),
			[]any{
				sdui.Bi("@提及智能路由（按 @ 接力 + PASS 跳过）", "@Mention Routing"),
				sdui.Bi("圆桌并发评审（全员同步独立评审）", "Parallel Roundtable"),
				sdui.Bi("顺序流水线（按成员顺序接力完善）", "Sequential Pipeline"),
			},
			roomModeIndex(uiSt.DraftRoomMode),
			"",
		),
		sdui.Column(
			"bots-new-room-members-col", 6,
			sdui.TextL("bots-new-room-members-lbl", sdui.Bi("选择房间成员（点击切换，至少 2 人，最多 6 人）", "Select Room Members (2–6 bots)"), 12, "medium", false, sdui.ToneNeutral),
			wrapRow("bots-new-room-members-wrap", 6, memberPills...),
		),
		sdui.Row("bots-new-room-acts", 8, "end", "center",
			iconButton("bots-new-room-cancel", sdui.Bi("取消", "Cancel"), "secondary", "", "new_room_cancel", false),
			iconButton("bots-new-room-submit", sdui.Bi("创建并进入房间", "Create Room"), "primary", "check_circle", "create_room_submit", selectedCount < MinRoomMembers || selectedCount > MaxRoomMembers),
		),
	)
}

type roomPromptSuggestion struct {
	Icon   string
	Tone   string
	TextZH string
	TextEN string
}

func roomStarterPrompts(room GroupRoom, members []BotPersona) []roomPromptSuggestion {
	hasHandle := func(h string) bool {
		for _, m := range members {
			if strings.EqualFold(m.Handle, h) {
				return true
			}
		}
		return false
	}
	if room.ID == "arch-council" || (hasHandle("architect") && hasHandle("security")) {
		return []roomPromptSuggestion{
			{Icon: "shield", Tone: "accent", TextZH: "评审当前核心模块架构边界与并发安全风险", TextEN: "Review module boundaries and concurrency safety risks"},
			{Icon: "search", Tone: "warning", TextZH: "排查认证与接口链路中的潜在安全漏洞", TextEN: "Audit auth and API paths for security vulnerabilities"},
			{Icon: "wrench", Tone: "success", TextZH: "梳理重构演进路径并补齐回归测试清单", TextEN: "Plan refactoring steps and regression test checklist"},
			{Icon: "sparkles", Tone: "purple", TextZH: "按多角色协同视角评审新功能设计方案", TextEN: "Collaborate across roles to review a new feature spec"},
		}
	}
	if hasHandle("frontend") || hasHandle("qa") {
		return []roomPromptSuggestion{
			{Icon: "shield", Tone: "accent", TextZH: "从交互体验与边界状态全面评审当前页面", TextEN: "Review page UX flows and edge-case states"},
			{Icon: "search", Tone: "warning", TextZH: "排查暗色主题与响应式布局的视觉细节", TextEN: "Inspect dark mode and responsive layout polish"},
			{Icon: "wrench", Tone: "success", TextZH: "规划端到端自动化测试与异常兜底用例", TextEN: "Design E2E tests and error fallback coverage"},
			{Icon: "sparkles", Tone: "purple", TextZH: "对比方案取舍并输出可执行优化清单", TextEN: "Compare trade-offs and produce an optimization checklist"},
		}
	}
	return []roomPromptSuggestion{
		{Icon: "shield", Tone: "accent", TextZH: "全面评估当前方案的边界条件与潜在风险", TextEN: "Evaluate edge cases and potential design risks"},
		{Icon: "search", Tone: "warning", TextZH: "定位核心实现中的性能瓶颈与隐藏缺陷", TextEN: "Investigate performance bottlenecks and hidden bugs"},
		{Icon: "wrench", Tone: "success", TextZH: "梳理分阶段重构计划与验收测试清单", TextEN: "Outline phased refactor plan and test checklist"},
		{Icon: "sparkles", Tone: "purple", TextZH: "围绕当前需求展开多角色协同讨论", TextEN: "Kick off a multi-role discussion on the current goal"},
	}
}

func roomWorkspaceOptions(room GroupRoom, projects []string) (labels []any, values []string, selected int) {
	labels = append(labels, sdui.Bi("轻量对话", "Quick Chat"))
	values = append(values, "")
	seen := map[string]bool{"": true}
	limit := min(8, len(projects))
	for _, p := range projects[:limit] {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		labels = append(labels, p)
		values = append(values, p)
	}
	cur := strings.TrimSpace(room.WorkDir)
	if cur != "" && !seen[cur] {
		labels = append(labels, cur)
		values = append(values, cur)
	}
	for i, v := range values {
		if v == cur {
			selected = i
			break
		}
	}
	return labels, values, selected
}

func renderRoomWorkspace(mgr *botManager, room GroupRoom, allBots []BotPersona, botByID map[string]BotPersona, projects []string, uiSt UIState, isDirect bool) sdui.UINode {
	// Resolve member personas in room order.
	members := make([]BotPersona, 0, len(room.MemberIDs))
	inRoom := make(map[string]bool, len(room.MemberIDs))
	for _, mid := range room.MemberIDs {
		inRoom[mid] = true
		if b, ok := botByID[mid]; ok {
			members = append(members, b)
		}
	}

	var mentionQuickBtns []sdui.UINode
	var heroMemberChips []sdui.UINode
	for _, b := range members {
		mentionQuickBtns = append(mentionQuickBtns, sdui.UINode{
			ID:       "bots-rm-ins-" + b.ID,
			Kind:     sdui.NodeButton,
			ActionID: "insert_mention:" + b.Handle,
			Props: map[string]any{
				"label":   "@" + b.Handle,
				"variant": "composer_chip",
				"tooltip": fmt.Sprintf("%s (%s)", b.Name, b.Provider),
			},
		})
		heroMemberChips = append(heroMemberChips, sdui.UINode{
			ID:       "bots-rm-hero-mem-" + b.ID,
			Kind:     sdui.NodeButton,
			ActionID: "insert_mention:" + b.Handle,
			Props: map[string]any{
				"label":   fmt.Sprintf("%s · @%s", b.Name, b.Handle),
				"variant": "composer_chip",
				"tooltip": fmt.Sprintf("点击在输入框插入 @%s（底层：%s）", b.Handle, b.Provider),
			},
		})
	}

	manageLabel := sdui.Bi("管理成员", "Members")
	if uiSt.ManagingRoomMembers {
		manageLabel = sdui.Bi("收起成员", "Done")
	}

	// ---- Slim, Calm Top Header Bar ----
	leftHdr := []sdui.UINode{
		sdui.UINode{
			ID:   "bots-rm-hdr-name",
			Kind: sdui.NodeText,
			Props: map[string]any{
				"text":      room.Name,
				"size":      13.5,
				"weight":    "semibold",
				"icon":      "users",
				"no_shrink": true,
			},
		},
		sdui.UINode{
			ID:       "bots-rm-hdr-mcount",
			Kind:     sdui.NodeButton,
			ActionID: "toggle_manage_members",
			Props: map[string]any{
				"label":   sdui.Bi(fmt.Sprintf("%d 位角色", len(members)), fmt.Sprintf("%d roles", len(members))),
				"variant": "composer_chip",
				"tooltip": sdui.Bi("点击管理群聊成员", "Manage room members"),
			},
		},
	}
	if room.Running {
		speaker := firstNonEmpty(room.ActiveSpeaker, "角色")
		leftHdr = append(leftHdr, sdui.UINode{
			ID:   "bots-rm-hdr-live",
			Kind: sdui.NodeStatusPill,
			Tone: sdui.ToneAccent,
			Props: map[string]any{
				"label":    sdui.Bi(fmt.Sprintf("%s 协作中 · Hop %d/%d", speaker, max(1, room.ActiveHop), mgr.Settings().MaxBotHops), fmt.Sprintf("%s · Hop %d/%d", speaker, max(1, room.ActiveHop), mgr.Settings().MaxBotHops)),
				"spinning": true,
			},
		})
	}

	rightHdr := []sdui.UINode{
		iconButton("bots-rm-manage-btn", manageLabel, "ghost", "users", "toggle_manage_members", false),
	}
	if len(room.Messages) > 0 {
		rightHdr = append(rightHdr, iconButton("bots-rm-clear-btn", sdui.Bi("清空", "Clear"), "ghost", "refresh", "clear_room", false))
	}
	if isDirect {
		rightHdr = append(rightHdr, iconButton("bots-direct-open-wb", sdui.Bi("工作台", "Workbench"), "ghost", "grid", "exit_direct_room", false))
	}
	rightHdr = append(rightHdr, sdui.UINode{
		ID:       "bots-rm-del-btn",
		Kind:     sdui.NodeButton,
		ActionID: "delete_room",
		Tone:     sdui.ToneDanger,
		Props: map[string]any{
			"label":   sdui.Bi("删除群聊", "Delete room"),
			"variant": "icon",
			"icon":    "trash",
			"tooltip": sdui.Bi("删除当前群聊", "Delete this room"),
		},
	})

	headerBar := sdui.UINode{
		ID:   "bots-rm-header-bar",
		Kind: sdui.NodeRow,
		Props: map[string]any{
			"gap":            10,
			"justify":        "space-between",
			"align":          "center",
			"pad_x":          20,
			"pad_y":          9,
			"bottom_divider": true,
			"no_shrink":      true,
		},
		Children: []sdui.UINode{
			fitRow("bots-rm-hdr-left", 8, "start", "center", leftHdr...),
			fitRow("bots-rm-hdr-right", 4, "end", "center", rightHdr...),
		},
	}

	// ---- Optional Collapsible Member Management Strip ----
	var memberDrawer *sdui.UINode
	if uiSt.ManagingRoomMembers {
		var togglePills []sdui.UINode
		for _, b := range allBots {
			togglePills = append(togglePills, sdui.PillButton(
				"bots-rm-tog-"+b.ID,
				fmt.Sprintf("%s (@%s)", b.Name, b.Handle),
				"toggle_room_member:"+b.ID,
				inRoom[b.ID],
				botToneForHandle(b.Handle),
			))
		}
		drawerCard := sdui.UINode{
			ID:   "bots-rm-manage-box",
			Kind: sdui.NodeInset,
			Props: map[string]any{
				"variant": "quiet",
				"padding": 12,
				"gap":     8,
			},
			Children: []sdui.UINode{
				sdui.TextL("bots-rm-manage-hint", sdui.Bi("点击下方角色标签即可增减房间成员（保持 2–6 位角色）：", "Click roles below to add/remove members (2–6 roles):"), 11.5, "medium", true, sdui.ToneNeutral),
				wrapRow("bots-rm-manage-pills", 6, togglePills...),
			},
		}
		if isDirect {
			wrapped := sdui.UINode{
				ID:   "bots-rm-manage-wrap",
				Kind: sdui.NodeColumn,
				Props: map[string]any{
					"align":     "center",
					"pad_x":     22,
					"pad_top":   10,
					"no_shrink": true,
				},
				Children: []sdui.UINode{
					{
						ID:       "bots-rm-manage-inner",
						Kind:     sdui.NodeColumn,
						Props:    map[string]any{"max_width": 740},
						Children: []sdui.UINode{drawerCard},
					},
				},
			}
			memberDrawer = &wrapped
		} else {
			memberDrawer = &drawerCard
		}
	}

	// ---- Message Stream OR Centered Native-Style Hero Empty State ----
	wsLabelZH := "轻量对话"
	wsLabelEN := "Quick Chat"
	wsIcon := "chat"
	if strings.TrimSpace(room.WorkDir) != "" {
		wsLabelZH = room.WorkDir
		wsLabelEN = room.WorkDir
		wsIcon = "folder"
	}

	var msgNodes []sdui.UINode
	if len(room.Messages) == 0 {
		prompts := roomStarterPrompts(room, members)
		promptCards := make([]sdui.UINode, 0, len(prompts))
		for idx, pr := range prompts {
			promptCards = append(promptCards, sdui.UINode{
				ID:       fmt.Sprintf("bots-rm-sug-%d", idx),
				Kind:     sdui.NodeButton,
				ActionID: fmt.Sprintf("fill_room_prompt:%d", idx),
				Props: map[string]any{
					"label":     sdui.Bi(pr.TextZH, pr.TextEN),
					"variant":   "prompt_card",
					"icon":      pr.Icon,
					"icon_tone": pr.Tone,
				},
			})
		}

		heroChildren := []sdui.UINode{
			{
				ID:   "bots-rm-hero-members",
				Kind: sdui.NodeRow,
				Props: map[string]any{
					"gap":     6,
					"align":   "center",
					"justify": "center",
					"wrap":    true,
				},
				Children: heroMemberChips,
			},
			sdui.Grid("bots-rm-sug-grid", 2, 10, promptCards...),
			{
				ID:   "bots-rm-hero-hints",
				Kind: sdui.NodeRow,
				Props: map[string]any{
					"gap":     14,
					"align":   "center",
					"justify": "center",
					"wrap":    true,
					"pad_y":   4,
				},
				Children: []sdui.UINode{
					fitRow("bots-rm-hint-at", 5, "start", "center",
						sdui.UINode{ID: "bots-rm-kc-at", Kind: sdui.NodeBadge, Props: map[string]any{"label": "@", "variant": "keycap"}},
						sdui.TextL("bots-rm-ht-at", sdui.Bi("精准点名", "Mention role"), 11, "regular", true, sdui.ToneNeutral),
					),
					fitRow("bots-rm-hint-send", 5, "start", "center",
						sdui.UINode{ID: "bots-rm-kc-send", Kind: sdui.NodeBadge, Props: map[string]any{"label": "↵", "variant": "keycap"}},
						sdui.TextL("bots-rm-ht-send", sdui.Bi("发送", "Send"), 11, "regular", true, sdui.ToneNeutral),
					),
					fitRow("bots-rm-hint-nl", 5, "start", "center",
						sdui.UINode{ID: "bots-rm-kc-nl", Kind: sdui.NodeBadge, Props: map[string]any{"label": "⇧↵", "variant": "keycap"}},
						sdui.TextL("bots-rm-ht-nl", sdui.Bi("换行", "New line"), 11, "regular", true, sdui.ToneNeutral),
					),
					fitRow("bots-rm-hint-hops", 5, "start", "center",
						sdui.UINode{ID: "bots-rm-kc-hops", Kind: sdui.NodeBadge, Props: map[string]any{"label": fmt.Sprintf("≤%d", mgr.Settings().MaxBotHops), "variant": "keycap"}},
						sdui.TextL("bots-rm-ht-hops", sdui.Bi("防环跳数上限", "Max hops"), 11, "regular", true, sdui.ToneNeutral),
					),
				},
			},
		}

		pillText := sdui.Bi(
			fmt.Sprintf("%d 位角色 · %s · %s", len(members), roomModeShort(room.Mode)["zh-Hans"], wsLabelZH),
			fmt.Sprintf("%d roles · %s · %s", len(members), roomModeShort(room.Mode)["en"], wsLabelEN),
		)
		subDesc := firstNonEmpty(room.Description, "向房间发送问题或指令，多位专职角色将按当前协作模式自动分工讨论")
		msgNodes = append(msgNodes, sdui.UINode{
			ID:   "bots-rm-msg-empty",
			Kind: sdui.NodeEmptyState,
			Props: map[string]any{
				"variant":   "hero",
				"icon":      "users",
				"title":     room.Name,
				"pill_icon": wsIcon,
				"pill_text": pillText,
				"subtitle":  subDesc,
			},
			Children: heroChildren,
		})
	} else {
		for idx, msg := range room.Messages {
			msgID := fmt.Sprintf("bots-msg-%d-%s", idx, msg.ID)
			ts := msg.Timestamp.Local().Format("15:04")
			switch {
			case msg.IsError:
				msgNodes = append(msgNodes, sdui.CardL(
					msgID, nil, nil, nil, sdui.ToneDanger,
					sdui.Row(msgID+"-hdr", 8, "space-between", "center",
						sdui.BadgeL(msgID+"-b", sdui.Bi("执行异常", "Error"), sdui.ToneDanger),
						sdui.TextL(msgID+"-ts", ts, 11, "regular", true, sdui.ToneNeutral),
					),
					sdui.TextL(msgID+"-txt", msg.Text, 12.5, "regular", false, sdui.ToneDanger),
				))
			case msg.Sender == "user":
				msgNodes = append(msgNodes, sdui.UINode{
					ID:   msgID,
					Kind: sdui.NodeCard,
					Props: map[string]any{
						"variant":   "user_bubble",
						"timestamp": ts,
					},
					Children: []sdui.UINode{
						{
							ID:    msgID + "-md",
							Kind:  sdui.NodeMarkdown,
							Props: map[string]any{"text": msg.Text},
						},
					},
				})
			default:
				name := firstNonEmpty(msg.SenderName, "@"+msg.Sender)
				avatar := firstNonEmpty(msg.Avatar, strings.ToUpper(msg.Sender[:min(3, len(msg.Sender))]))
				stepBadge := fmt.Sprintf("Hop #%d", msg.Hop)
				if msg.Mode == RoomModePipeline {
					stepBadge = fmt.Sprintf("Step #%d", msg.Hop)
				} else if msg.Mode == RoomModeRoundtable {
					stepBadge = "Roundtable"
				}
				metaSub := "@" + msg.Sender
				if msg.Provider != "" {
					metaSub += " · " + msg.Provider
				}
				metaSub += " · " + stepBadge
				msgNodes = append(msgNodes, sdui.UINode{
					ID:   msgID,
					Kind: sdui.NodeCard,
					Props: map[string]any{
						"variant": "assistant_msg",
					},
					Children: []sdui.UINode{
						sdui.Row(msgID+"-hdr", 8, "space-between", "center",
							fitRow(msgID+"-who", 7, "start", "center",
								sdui.BadgeL(msgID+"-av", avatar, botToneForHandle(msg.Sender)),
								sdui.TextL(msgID+"-nm", name, 13, "semibold", false, sdui.ToneNeutral),
								sdui.TextL(msgID+"-meta", metaSub, 11.5, "regular", true, sdui.ToneNeutral),
							),
							sdui.TextL(msgID+"-ts", ts, 11, "regular", true, sdui.ToneNeutral),
						),
						sdui.UINode{
							ID:    msgID + "-md",
							Kind:  sdui.NodeMarkdown,
							Props: map[string]any{"text": msg.Text},
						},
					},
				})
			}
		}
	}

	if room.Running {
		speaker := firstNonEmpty(room.ActiveSpeaker, "角色")
		msgNodes = append(msgNodes, sdui.Row(
			"bots-rm-live-row", 10, "space-between", "center",
			sdui.UINode{
				ID:   "bots-rm-live-pill",
				Kind: sdui.NodeStatusPill,
				Tone: sdui.ToneAccent,
				Props: map[string]any{
					"label":    sdui.Bi(fmt.Sprintf("%s 正在思考并生成回复（Hop %d/%d）…", speaker, max(1, room.ActiveHop), mgr.Settings().MaxBotHops), fmt.Sprintf("%s thinking (Hop %d)…", speaker, max(1, room.ActiveHop))),
					"spinning": true,
				},
			},
			iconButton("bots-rm-stop-btn", sdui.Bi("停止接力", "Stop"), "danger_outline", "stop", "stop_room", false),
		))
	}

	// ---- Floating Native-Style Composer Surface ----
	inputKey := fmt.Sprintf("room_msg_%s_%d", room.ID, uiSt.RoomInputNonce)
	wsLabels, _, wsSelIdx := roomWorkspaceOptions(room, projects)

	toolbarLeft := []sdui.UINode{
		{
			ID:       "bots-rm-ws-dd-" + room.ID,
			Kind:     sdui.NodeSelect,
			BindKey:  "room_ws_dd_" + room.ID,
			ActionID: "set_room_workspace_dd",
			Props: map[string]any{
				"variant":  "composer_dropdown",
				"icon":     wsIcon,
				"options":  wsLabels,
				"selected": wsSelIdx,
			},
		},
		{
			ID:       "bots-rm-mode-dd-" + room.ID,
			Kind:     sdui.NodeSelect,
			BindKey:  "room_mode_dd_" + room.ID,
			ActionID: "set_room_mode_dd",
			Props: map[string]any{
				"variant": "composer_dropdown",
				"icon":    "sparkles",
				"options": []any{
					sdui.Bi("@提及路由", "@Mention"),
					sdui.Bi("并发圆桌", "Roundtable"),
					sdui.Bi("顺序流水线", "Pipeline"),
				},
				"selected": roomModeIndex(room.Mode),
			},
		},
	}
	if len(mentionQuickBtns) > 0 {
		toolbarLeft = append(toolbarLeft, sdui.TextL("bots-rm-tb-sep", "·", 12, "regular", true, sdui.ToneNeutral))
		limit := min(4, len(mentionQuickBtns))
		toolbarLeft = append(toolbarLeft, mentionQuickBtns[:limit]...)
	}

	var sendOrStopBtn sdui.UINode
	if room.Running {
		sendOrStopBtn = sdui.UINode{
			ID:       "bots-rm-send-btn",
			Kind:     sdui.NodeButton,
			ActionID: "stop_room",
			Props: map[string]any{
				"label":   sdui.Bi("停止", "Stop"),
				"variant": "send_circle",
				"icon":    "stop",
				"tooltip": sdui.Bi("停止本轮多角色接力", "Stop collaboration"),
			},
		}
	} else {
		sendOrStopBtn = sdui.UINode{
			ID:       "bots-rm-send-btn",
			Kind:     sdui.NodeButton,
			ActionID: "send_room_message",
			Props: map[string]any{
				"label":          sdui.Bi("发送", "Send"),
				"variant":        "send_circle",
				"icon":           "arrow_up",
				"bind_input_key": inputKey,
				"tooltip":        sdui.Bi("发送 (Enter)", "Send (Enter)"),
			},
		}
	}

	composerSurface := sdui.UINode{
		ID:   "bots-rm-composer-card",
		Kind: sdui.NodeCard,
		Props: map[string]any{
			"variant": "composer",
		},
		Children: []sdui.UINode{
			{
				ID:       "bots-rm-input-" + inputKey,
				Kind:     sdui.NodeInput,
				BindKey:  inputKey,
				ActionID: "send_room_message",
				Props: map[string]any{
					"variant":     "composer",
					"placeholder": sdui.Bi(fmt.Sprintf("向「%s」发送问题或指令，输入 @ 点名特定角色…", room.Name), fmt.Sprintf("Ask %s anything, or type @ to mention a role…", room.Name)),
					"value":       uiSt.RoomInputSeed,
				},
			},
			sdui.Row("bots-rm-toolbar", 8, "space-between", "center",
				sdui.UINode{
					ID:   "bots-rm-tb-left",
					Kind: sdui.NodeRow,
					Props: map[string]any{
						"gap":   4,
						"align": "center",
						"wrap":  true,
						"grow":  true,
					},
					Children: toolbarLeft,
				},
				fitRow("bots-rm-tb-right", 6, "end", "center", sendOrStopBtn),
			),
		},
	}

	if isDirect {
		scrollArea := sdui.UINode{
			ID:   "bots-rm-scroll-" + room.ID,
			Kind: sdui.NodeScroll,
			Props: map[string]any{
				"grow":           true,
				"center_content": len(room.Messages) == 0,
				"max_width":      740,
				"pad_x":          24,
				"pad_y":          20,
				"gap":            16,
			},
			Children: msgNodes,
		}
		composerDock := sdui.UINode{
			ID:   "bots-rm-composer-dock",
			Kind: sdui.NodeColumn,
			Props: map[string]any{
				"align":      "center",
				"pad_top":    6,
				"pad_bottom": 16,
				"pad_x":      22,
				"no_shrink":  true,
			},
			Children: []sdui.UINode{
				{
					ID:       "bots-rm-composer-inner",
					Kind:     sdui.NodeColumn,
					Props:    map[string]any{"max_width": 740, "gap": 6},
					Children: []sdui.UINode{composerSurface},
				},
			},
		}
		children := []sdui.UINode{headerBar}
		if memberDrawer != nil {
			children = append(children, *memberDrawer)
		}
		children = append(children, scrollArea, composerDock)
		return sdui.UINode{
			ID:   "bots-page-root",
			Kind: sdui.NodeColumn,
			Props: map[string]any{
				"full_height": true,
				"gap":         0,
			},
			Children: children,
		}
	}

	// ---- Workbench Right Pane (Compact Unified Style) ----
	wbScroll := sdui.UINode{
		ID:   "bots-rm-scroll-" + room.ID,
		Kind: sdui.NodeScroll,
		Props: map[string]any{
			"min_height":     460,
			"max_height":     520,
			"center_content": len(room.Messages) == 0,
			"pad_x":          8,
			"pad_y":          12,
			"gap":            14,
		},
		Children: msgNodes,
	}
	wbChildren := []sdui.UINode{headerBar}
	if memberDrawer != nil {
		wbChildren = append(wbChildren, *memberDrawer)
	}
	wbChildren = append(wbChildren, wbScroll, composerSurface)
	return sdui.Column("bots-rm-workspace", 12, wbChildren...)
}

func renderPersonasTab(mgr *botManager, bots []BotPersona, projects []string, enabledAgents []sidecar.EnabledAgentSummary, uiSt UIState) sdui.UINode {
	q := strings.ToLower(strings.TrimSpace(uiSt.BotSearch))
	var filtered []BotPersona
	for _, b := range bots {
		if q == "" || strings.Contains(strings.ToLower(b.Name), q) ||
			strings.Contains(strings.ToLower(b.Handle), q) ||
			strings.Contains(strings.ToLower(b.Tag), q) ||
			strings.Contains(strings.ToLower(b.Provider), q) {
			filtered = append(filtered, b)
		}
	}

	var listNodes []sdui.UINode
	listNodes = append(listNodes, sdui.UINode{
		ID:       "bots-dir-search",
		Kind:     sdui.NodeInput,
		BindKey:  "bots_search",
		ActionID: "search_bots",
		Props: map[string]any{
			"variant":     "search",
			"placeholder": sdui.Bi("搜索角色名称、@handle 或 Agent…", "Search personas, @handle, or agent…"),
			"value":       uiSt.BotSearch,
		},
	})
	for _, b := range filtered {
		selected := !uiSt.CreatingBot && b.ID == uiSt.SelectedBotID
		listNodes = append(listNodes, sdui.UINode{
			ID:       "bots-dir-item-" + b.ID,
			Kind:     sdui.NodeListItem,
			ActionID: "select_bot:" + b.ID,
			Tone:     botToneForHandle(b.Handle),
			Props: map[string]any{
				"variant":    "channel_pill",
				"title":      b.Name,
				"subtitle":   fmt.Sprintf("@%s · %s", b.Handle, b.Provider),
				"meta":       fmt.Sprintf("#%d", b.TopicSeq),
				"meta_badge": b.TurnCount > 0,
				"selected":   selected,
				"icon":       "bot",
			},
		})
	}
	if len(filtered) == 0 {
		listNodes = append(listNodes, sdui.TextL("bots-dir-empty", sdui.Bi("未找到匹配的角色", "No matching personas"), 12, "regular", true, sdui.ToneNeutral))
	}

	// Quick add extra specialist templates not yet added.
	existingHandles := make(map[string]bool, len(bots))
	for _, b := range bots {
		existingHandles[b.Handle] = true
	}
	var extraNodes []sdui.UINode
	for _, tpl := range extraBotTemplates {
		if existingHandles[tpl.Handle] {
			continue
		}
		extraNodes = append(extraNodes, sdui.UINode{
			ID:   "bots-extra-tpl-" + tpl.Handle,
			Kind: sdui.NodeCard,
			Props: map[string]any{
				"variant": "quiet",
				"padding": 10,
				"gap":     4,
			},
			Children: []sdui.UINode{
				sdui.Row("bots-extra-hdr-"+tpl.Handle, 6, "space-between", "center",
					sdui.TextL("bots-extra-name-"+tpl.Handle, tpl.Name, 12.5, "medium", false, sdui.ToneNeutral),
					iconButton("bots-extra-add-"+tpl.Handle, sdui.Bi("添加", "Add"), "subtle", "plus", "add_bot_template:"+tpl.Handle, false),
				),
				sdui.TextL("bots-extra-meta-"+tpl.Handle, fmt.Sprintf("@%s · %s", tpl.Handle, tpl.Provider), 11, "regular", true, sdui.ToneNeutral),
			},
		})
	}

	leftChildren := []sdui.UINode{
		sdui.CardL(
			"bots-dir-list-card",
			sdui.Bi("角色列表", "Personas"),
			nil,
			fmt.Sprintf("%d", len(bots)),
			sdui.ToneAccent,
			listNodes...,
		),
	}
	if len(extraNodes) > 0 {
		leftChildren = append(leftChildren, sdui.Column(
			"bots-extra-sec", 8,
			sdui.TextL("bots-extra-lbl", sdui.Bi("快捷扩展角色", "Quick Persona Presets"), 11.5, "medium", true, sdui.ToneNeutral),
			sdui.Column("bots-extra-list", 8, extraNodes...),
		))
	}
	leftRail := sdui.Column("bots-dir-left", 12, leftChildren...)

	// ---- Right Detail or Create/Edit Form ----
	var rightPane sdui.UINode
	switch {
	case uiSt.CreatingBot:
		draftProv := uiSt.DraftBotProvider
		if draftProv == "" && len(enabledAgents) > 0 {
			draftProv = enabledAgents[0].ID
		}
		rightPane = renderBotFormCard(BotPersona{Provider: draftProv, Model: uiSt.DraftBotModel}, false, projects, enabledAgents, uiSt)
	case uiSt.EditingBotID != "":
		if cur, ok := mgr.FindByHandleOrID(uiSt.EditingBotID); ok {
			rightPane = renderBotFormCard(cur, true, projects, enabledAgents, uiSt)
		} else {
			rightPane = renderBotFormCard(BotPersona{Provider: uiSt.DraftBotProvider, Model: uiSt.DraftBotModel}, false, projects, enabledAgents, uiSt)
		}
	default:
		if cur, ok := mgr.FindByHandleOrID(uiSt.SelectedBotID); ok {
			rightPane = renderBotDetailPane(mgr, cur)
		} else {
			rightPane = sdui.CardL(
				"bots-dir-none-card", nil, nil, nil, sdui.ToneNeutral,
				sdui.EmptyState(
					"bots-dir-none",
					sdui.Bi("选择一位角色查看详情或新建角色", "Select or Create a Persona Bot"),
					sdui.Bi("每个角色可独立配置系统指令、偏好 Agent、模型与默认工作区。", "Each persona holds independent instructions, agent provider, model, and workspace."),
					iconButton("bots-dir-none-btn", sdui.Bi("新建角色", "New Bot"), "primary", "plus", "new_bot_open", false),
				),
			)
		}
	}

	return sdui.UINode{
		ID:   "bots-dir-split",
		Kind: sdui.NodeSplitPane,
		Props: map[string]any{
			"left_width": 286,
			"gap":        14,
		},
		Children: []sdui.UINode{leftRail, rightPane},
	}
}

func renderBotFormCard(bot BotPersona, editing bool, projects []string, enabledAgents []sidecar.EnabledAgentSummary, uiSt UIState) sdui.UINode {
	pfx := "bot_form_"
	sfx := ""
	actionID := "create_bot"
	title := sdui.Bi("新建专职角色", "Create Custom Role")
	subtitle := sdui.Bi("配置角色名称、@handle、本机已启用 Agent 与其可用模型", "Configure display name, @handle, locally enabled coding agent, and model")
	submitLabel := sdui.Bi("创建角色", "Create Bot")
	if editing {
		pfx = "bot_edit_"
		sfx = "_" + bot.ID
		actionID = "save_bot_edit"
		title = sdui.Bi("编辑角色 · "+bot.Name, "Edit Persona · "+bot.Name)
		subtitle = sdui.Bi("修改将实时持久化到本地存储，切换底层 Agent 后右侧可用模型将自动联动", "Changes persist locally; model dropdown updates automatically when changing Agent")
		submitLabel = sdui.Bi("保存修改", "Save Changes")
	}

	curProv := firstNonEmpty(uiSt.DraftBotProvider, bot.Provider)
	curModel := bot.Model
	if uiSt.DraftBotProvider != "" {
		curModel = uiSt.DraftBotModel
	}
	agentIDs, agentLabels, agentIdx := buildAgentSelectOptions(enabledAgents, curProv, editing)
	activeProv := curProv
	if agentIdx >= 0 && agentIdx < len(agentIDs) {
		activeProv = agentIDs[agentIdx]
	}
	_, modelLabels, modelIdx := buildModelDropdownOptions(
		enabledAgents,
		activeProv,
		curModel,
		sdui.Bi("跟随 Agent 默认模型", "Follow Agent Default"),
	)
	wdHint := ""
	if len(projects) > 0 && bot.WorkDir == "" {
		wdHint = projects[0]
	}

	return sdui.CardL(
		"bots-editor-card"+sfx,
		title,
		subtitle,
		nil,
		sdui.ToneAccent,
		sdui.Grid("bots-ed-row1"+sfx, 2, 12,
			sdui.InputL("bots-ed-name"+sfx, pfx+"name"+sfx, sdui.Bi("角色名称（必填）", "Display Name (Required)"), sdui.Bi("例如：Rust 并发性能专家", "Rust Performance Engineer"), bot.Name),
			sdui.InputL("bots-ed-handle"+sfx, pfx+"handle"+sfx, sdui.Bi("引用句柄 @handle（必填，英文/数字）", "Handle (Required)"), "rust-perf", bot.Handle),
		),
		sdui.Grid("bots-ed-row2"+sfx, 2, 12,
			sdui.InputL("bots-ed-avatar"+sfx, pfx+"avatar"+sfx, sdui.Bi("徽标缩写（1–4 字符）", "Badge (1–4 chars)"), "RST", bot.Avatar),
			sdui.InputL("bots-ed-tag"+sfx, pfx+"tag"+sfx, sdui.Bi("领域标签", "Role Tag"), sdui.Bi("例如：性能 / 后端", "Perf / Backend"), bot.Tag),
		),
		sdui.Grid("bots-ed-row3"+sfx, 2, 12,
			sdui.UINode{
				ID:       "bots-ed-provider" + sfx,
				Kind:     sdui.NodeSelect,
				BindKey:  pfx + "provider" + sfx,
				ActionID: "bot_form_provider_change",
				Props: map[string]any{
					"label":    sdui.Bi("底层编码 Agent（本机已启用）", "Enabled Coding Agent"),
					"options":  agentLabels,
					"selected": agentIdx,
					"variant":  "dropdown",
				},
			},
			sdui.UINode{
				ID:       "bots-ed-model-" + activeProv + sfx,
				Kind:     sdui.NodeSelect,
				BindKey:  pfx + "model_" + activeProv + sfx,
				ActionID: "bot_form_model_change",
				Props: map[string]any{
					"label":    sdui.Bi("指定模型（可选）", "Model (Optional)"),
					"options":  modelLabels,
					"selected": modelIdx,
					"variant":  "dropdown",
				},
			},
		),
		sdui.UINode{
			ID:      "bots-ed-workdir" + sfx,
			Kind:    sdui.NodeInput,
			BindKey: pfx + "workdir" + sfx,
			Props: map[string]any{
				"label":       sdui.Bi("默认工作区目录或项目名（可选）", "Default Workspace / Project (Optional)"),
				"placeholder": firstNonEmpty(wdHint, "/path/to/repo"),
				"value":       bot.WorkDir,
				"picker":      "folder",
			},
		},
		sdui.UINode{
			ID:      "bots-ed-prompt" + sfx,
			Kind:    sdui.NodeInput,
			BindKey: pfx + "prompt" + sfx,
			Props: map[string]any{
				"label":       sdui.Bi("系统人设指令（必填）", "System Persona Instructions (Required)"),
				"placeholder": sdui.Bi("清晰描述该角色的职责边界、审查重点、输出格式偏好与禁止事项…", "Describe responsibilities, review criteria, output format, and constraints…"),
				"value":       bot.SystemPrompt,
				"multiline":   true,
			},
		},
		sdui.Row("bots-ed-acts"+sfx, 8, "end", "center",
			iconButton("bots-ed-cancel"+sfx, sdui.Bi("取消", "Cancel"), "secondary", "", "bot_form_cancel", false),
			iconButton("bots-ed-submit"+sfx, submitLabel, "primary", "check_circle", actionID, false),
		),
	)
}

func renderBotDetailPane(mgr *botManager, bot BotPersona) sdui.UINode {
	cfg := mgr.Settings()
	turnPct := 0.0
	if cfg.MaxTopicTurns > 0 {
		turnPct = min(100, float64(bot.TurnCount)*100/float64(cfg.MaxTopicTurns))
	}
	tokPct := 0.0
	if cfg.MaxTopicTokens > 0 {
		tokPct = min(100, float64(bot.EstTokens)*100/float64(cfg.MaxTopicTokens))
	}

	var badges []sdui.UINode
	badges = append(badges,
		sdui.BadgeL("bots-det-av", bot.Avatar+" · @"+bot.Handle, botToneForHandle(bot.Handle)),
		sdui.BadgeL("bots-det-pv", bot.Provider, sdui.ToneNeutral),
	)
	if bot.Model != "" {
		badges = append(badges, sdui.BadgeL("bots-det-md", bot.Model, sdui.ToneNeutral))
	}
	if bot.Tag != "" {
		badges = append(badges, sdui.BadgeL("bots-det-tag", bot.Tag, sdui.ToneAccent))
	}

	wdDisplay := firstNonEmpty(bot.WorkDir, "跟随当前活跃项目")
	snippetNodes := make([]sdui.UINode, 0, len(bot.ActiveSnippets))
	for i, sn := range lastN(bot.ActiveSnippets, 4) {
		snippetNodes = append(snippetNodes, sdui.TextL(fmt.Sprintf("bots-det-sn-%d", i), "• "+sn, 12, "regular", true, sdui.ToneNeutral))
	}
	if len(snippetNodes) == 0 {
		snippetNodes = append(snippetNodes, sdui.TextL("bots-det-sn-empty", sdui.Bi("当前话题尚无对话记录，点击「发起 1v1 对话」或在输入框键入 @bot:"+bot.Handle+" 即可开始。", "No turns in active topic yet. Start a 1-on-1 or type @bot:"+bot.Handle+" in chat."), 12, "regular", true, sdui.ToneNeutral))
	}

	return sdui.Column(
		"bots-det-col",
		12,
		sdui.CardL(
			"bots-det-hero",
			bot.Name,
			sdui.Bi(fmt.Sprintf("在任意对话输入框键入 @bot:%s 或 /bot %s <问题> 即可一键应用该角色人设", bot.Handle, bot.Handle), fmt.Sprintf("Use @bot:%s or /bot %s <prompt> in any chat composer", bot.Handle, bot.Handle)),
			sdui.Bi(fmt.Sprintf("Topic #%d", bot.TopicSeq), fmt.Sprintf("Topic #%d", bot.TopicSeq)),
			sdui.ToneAccent,
			wrapRow("bots-det-badges", 6, badges...),
			wrapRow("bots-det-acts", 8,
				iconButton("bots-det-launch", sdui.Bi("发起 1v1 对话", "Start 1-on-1"), "primary", "chat", "launch_bot_1on1:"+bot.ID, false),
				iconButton("bots-det-edit", sdui.Bi("编辑人设", "Edit"), "secondary", "edit", "edit_bot_open", false),
				iconButton("bots-det-dup", sdui.Bi("复制副本", "Duplicate"), "secondary", "copy", "duplicate_bot", false),
				iconButton("bots-det-rot", sdui.Bi("归档并开新话题", "New Topic"), "ghost", "archive", "rotate_bot_topic", false),
				iconButton("bots-det-del", sdui.Bi("删除", "Delete"), "ghost", "trash", "delete_bot", false),
			),
		),
		sdui.CardL(
			"bots-det-prompt-card",
			sdui.Bi("系统人设指令", "System Instructions"),
			sdui.Bi("默认工作区："+wdDisplay, "Default workspace: "+wdDisplay),
			nil,
			sdui.ToneNeutral,
			sdui.Inset(
				"bots-det-prompt-inset",
				sdui.UINode{
					ID:    "bots-det-prompt-md",
					Kind:  sdui.NodeMarkdown,
					Props: map[string]any{"text": bot.SystemPrompt},
				},
			),
		),
		sdui.CardL(
			"bots-det-topic-card",
			sdui.Bi(fmt.Sprintf("当前 1v1 话题健康度（Topic #%d）", bot.TopicSeq), fmt.Sprintf("Active 1-on-1 Topic Health (Topic #%d)", bot.TopicSeq)),
			sdui.Bi(fmt.Sprintf("超过 %d 轮、%dk tokens 或空闲 %d 小时自动归档轮换；已有 %d 个历史归档", cfg.MaxTopicTurns, cfg.MaxTopicTokens/1000, cfg.TopicIdleHours, len(bot.ArchivedTopics)), fmt.Sprintf("Auto-rotates at %d turns / %dk tokens / %dh idle · %d archived", cfg.MaxTopicTurns, cfg.MaxTopicTokens/1000, cfg.TopicIdleHours, len(bot.ArchivedTopics))),
			nil,
			sdui.ToneNeutral,
			sdui.Grid("bots-det-prog-grid", 2, 12,
				sdui.Progress("bots-det-p-turns", fmt.Sprintf("已对话轮数 %d / %d", bot.TurnCount, cfg.MaxTopicTurns), turnPct, sdui.ToneAccent),
				sdui.Progress("bots-det-p-tok", fmt.Sprintf("估算上下文 %d / %d tokens", bot.EstTokens, cfg.MaxTopicTokens), tokPct, sdui.ToneSuccess),
			),
			sdui.Column("bots-det-sn-list", 4, snippetNodes...),
		),
	)
}

func renderArchivesTab(mgr *botManager, bots []BotPersona, uiSt UIState) sdui.UINode {
	var filterPills []sdui.UINode
	filterPills = append(filterPills, sdui.PillButton("bots-arc-all", "全部角色", "filter_archive_bot:", uiSt.ArchiveBotFilter == "", sdui.ToneAccent))
	for _, b := range bots {
		filterPills = append(filterPills, sdui.PillButton("bots-arc-f-"+b.ID, "@"+b.Handle, "filter_archive_bot:"+b.ID, uiSt.ArchiveBotFilter == b.ID, botToneForHandle(b.Handle)))
	}

	archives := mgr.SearchArchivedTranscripts(uiSt.ArchiveBotFilter, uiSt.ArchiveQuery)

	filterCard := sdui.UINode{
		ID:   "bots-arc-filter-card",
		Kind: sdui.NodeCard,
		Props: map[string]any{
			"padding": 14,
			"gap":     10,
		},
		Children: []sdui.UINode{
			sdui.UINode{
				ID:       "bots-arc-search",
				Kind:     sdui.NodeInput,
				BindKey:  "archive_search",
				ActionID: "search_archive",
				Props: map[string]any{
					"variant":     "search",
					"placeholder": sdui.Bi("按关键词搜索历史归档话题摘要或对话片段…", "Search archived topic summaries and snippets…"),
					"value":       uiSt.ArchiveQuery,
				},
			},
			wrapRow("bots-arc-pills", 6, filterPills...),
		},
	}

	if len(archives) == 0 {
		return sdui.Column(
			"bots-arc-root", 12,
			filterCard,
			sdui.CardL(
				"bots-arc-empty-card", nil, nil, nil, sdui.ToneNeutral,
				sdui.EmptyState(
					"bots-arc-empty",
					sdui.Bi("暂无归档话题记录", "No Archived Topics Yet"),
					sdui.Bi("当 1v1 角色对话达到轮数/Token 上限、空闲超 24 小时，或在角色详情页点击「归档并开新话题」时，摘要会自动归档到此处供随时检索。", "Archives appear here automatically when a 1-on-1 topic rotates due to turns, token budget, idle timeout, or manual rotation."),
				),
			),
		)
	}

	var arcCards []sdui.UINode
	for i, arc := range archives {
		cid := fmt.Sprintf("bots-arc-card-%d-%s-%d", i, arc.BotHandle, arc.TopicSeq)
		reasonText := archiveReasonLabel(arc.Reason)
		var snNodes []sdui.UINode
		for j, sn := range arc.Snippets {
			snNodes = append(snNodes, sdui.TextL(fmt.Sprintf("%s-sn-%d", cid, j), "• "+sn, 12, "regular", true, sdui.ToneNeutral))
		}
		cardChildren := []sdui.UINode{
			sdui.Row(cid+"-hdr", 8, "space-between", "center",
				fitRow(cid+"-left", 6, "start", "center",
					sdui.BadgeL(cid+"-bot", "@"+arc.BotHandle, botToneForHandle(arc.BotHandle)),
					sdui.TextL(cid+"-title", fmt.Sprintf("%s · Topic #%d", firstNonEmpty(arc.BotName, "@"+arc.BotHandle), arc.TopicSeq), 13, "semibold", false, sdui.ToneNeutral),
					sdui.BadgeL(cid+"-reason", reasonText, sdui.ToneNeutral),
				),
				sdui.TextL(cid+"-meta", fmt.Sprintf("%d 轮 · ~%d tokens · %s", arc.Turns, arc.EstTokens, arc.ClosedAt.Local().Format("01-02 15:04")), 11.5, "regular", true, sdui.ToneNeutral),
			),
			sdui.TextL(cid+"-sum", arc.Summary, 12.5, "regular", false, sdui.ToneNeutral),
		}
		if len(snNodes) > 0 {
			cardChildren = append(cardChildren, sdui.Inset(cid+"-ins", sdui.Column(cid+"-snc", 4, snNodes...)))
		}
		arcCards = append(arcCards, sdui.UINode{
			ID:       cid,
			Kind:     sdui.NodeCard,
			Props:    map[string]any{"padding": 14, "gap": 8},
			Children: cardChildren,
		})
	}

	return sdui.Column("bots-arc-root", 12, append([]sdui.UINode{filterCard}, arcCards...)...)
}

func archiveReasonLabel(reason string) sdui.LocalizedText {
	switch reason {
	case "idle_timeout_24h":
		return sdui.Bi("空闲超时自动归档", "Idle Auto-Rotation")
	case "max_turns_reached":
		return sdui.Bi("达到轮数上限", "Max Turns Reached")
	case "token_budget_reached":
		return sdui.Bi("达到 Token 上限", "Token Budget Reached")
	case "manual_rotation":
		return sdui.Bi("手动开启新话题", "Manual Rotation")
	default:
		return sdui.Bi(reason, reason)
	}
}

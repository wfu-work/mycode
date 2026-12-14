package main

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
)

var (
	agentOptions       = []string{"claude", "codex", "antigravity", "gemini", "opencode"}
	replyFormatOptions = []string{"stream", "card", "text"}
	dmModeOptions      = []string{"open", "allowlist", "self_only"}
	groupModeOptions   = []string{"mention", "all", "disabled"}
)

func indexOfStr(list []string, val string) int {
	for i, s := range list {
		if strings.EqualFold(s, strings.TrimSpace(val)) {
			return i
		}
	}
	return 0
}

func (b *imBridge) renderView(req sdui.ViewRequest) *sdui.UIResponse {
	online, total, byPlatform := b.botCounts()
	routes := b.listActiveRoutes()

	// Compact sidebar footer status pill slot.
	if req.Kind == "slot" || req.SlotID == sdui.SlotSidebarFooterWidgets {
		tone := sdui.ToneNeutral
		if online > 0 {
			tone = sdui.ToneSuccess
		} else if total > 0 {
			tone = sdui.ToneWarning
		}
		pill := sdui.StatusPillL(
			"im-footer-pill",
			sdui.Bi(
				fmt.Sprintf("IM %d/%d 在线 · %d 路由", online, total, len(routes)),
				fmt.Sprintf("IM %d/%d online · %d routes", online, total, len(routes)),
			),
			tone,
		)
		return &sdui.UIResponse{Root: &pill}
	}

	b.mu.RLock()
	uiSt := b.ui
	gs := b.global
	st := b.stats
	var qrCopy *QRSession
	if uiSt.ActiveQR != nil {
		cp := *uiSt.ActiveQR
		qrCopy = &cp
	}
	b.mu.RUnlock()

	if !isValidPlatform(uiSt.SelectedPlatform) {
		uiSt.SelectedPlatform = platformFeishu
	}
	if uiSt.ActiveTab == "" {
		uiSt.ActiveTab = "bots"
	}

	var rootChildren []sdui.UINode
	if req.Kind != "settings" {
		rootChildren = append(rootChildren, sdui.PageHeader(
			"im-hdr",
			sdui.Bi("IM 渠道", "IM Channels"),
			sdui.Bi("让聊天机器人轻松接入 MyCode，支持九大主流 IM 渠道多机器人独立工作区与长连接", "Connect 9 mainstream IM platforms to MyCode with multi-bot workspace isolation and long-connection runtimes"),
		))
	}

	// Top section navigation bar (clean segmented tabs + total online status pill).
	tabIndex := 0
	switch uiSt.ActiveTab {
	case "routes":
		tabIndex = 1
	case "history":
		tabIndex = 2
	case "global":
		tabIndex = 3
	}
	onlineTone := sdui.ToneNeutral
	if total > 0 && online == total {
		onlineTone = sdui.ToneSuccess
	} else if online > 0 {
		onlineTone = sdui.ToneWarning
	} else if total > 0 {
		onlineTone = sdui.ToneDanger
	}

	rootChildren = append(rootChildren, sdui.Row(
		"im-top-nav", 10, "space-between", "center",
		sdui.Segmented(
			"im-tab-seg",
			"im_active_tab",
			[]any{
				sdui.Bi("IM 机器人", "IM Bots"),
				sdui.Bi(fmt.Sprintf("活跃路由 (%d)", len(routes)), fmt.Sprintf("Routes (%d)", len(routes))),
				sdui.Bi("群消息与补发", "History & Outbox"),
				sdui.Bi("全局设置", "Global Settings"),
			},
			tabIndex,
			"switch_tab",
		),
		sdui.StatusPillL(
			"im-online-pill",
			sdui.Bi(fmt.Sprintf("共 %d / %d 在线", online, total), fmt.Sprintf("%d / %d total online", online, total)),
			onlineTone,
		),
	))

	switch uiSt.ActiveTab {
	case "routes":
		rootChildren = append(rootChildren, b.renderRoutesTab(routes, st))
	case "history":
		rootChildren = append(rootChildren, b.renderHistoryAndDeferredTab())
	case "global":
		rootChildren = append(rootChildren, b.renderGlobalSettingsTab(gs))
	default:
		rootChildren = append(rootChildren, b.renderBotsSplitWorkspace(uiSt, qrCopy, byPlatform, online, total))
	}

	root := sdui.Column("im-root", 14, rootChildren...)
	return &sdui.UIResponse{Root: &root}
}

func (b *imBridge) renderBotsSplitWorkspace(uiSt uiState, qr *QRSession, byPlatform map[imPlatform]int, online, total int) sdui.UINode {
	// Left 9-platform pill navigation rail (dsh-im style).
	railItems := make([]sdui.UINode, 0, len(allPlatforms))
	for _, meta := range allPlatforms {
		props := map[string]any{
			"title":     sdui.Bi(meta.NameZH, meta.NameEN),
			"icon":      meta.Icon,
			"icon_size": 22.0,
			"variant":   "channel_pill",
			"selected":  uiSt.SelectedPlatform == meta.ID,
		}
		cnt := byPlatform[meta.ID]
		if cnt > 0 {
			props["meta"] = strconv.Itoa(cnt)
			props["meta_badge"] = true
		}
		railItems = append(railItems, sdui.UINode{
			ID:       "im-ch-" + string(meta.ID),
			Kind:     sdui.NodeListItem,
			ActionID: "select_platform:" + string(meta.ID),
			Tone:     sdui.ToneAccent,
			Props:    props,
		})
	}
	leftRail := sdui.Column("im-platform-rail", 7, railItems...)

	// Right platform bot workspace.
	meta := platformMetaByID(uiSt.SelectedPlatform)
	platBots := b.listBotsByPlatform(uiSt.SelectedPlatform)
	platOnline := 0
	for _, bt := range platBots {
		if b.getBotStatus(bt.ID).State == "running" {
			platOnline++
		}
	}

	var rightChildren []sdui.UINode

	// Action bar: [扫码接入机器人]  [手动接入]   ...   [X / Y 在线]
	platTone := sdui.ToneNeutral
	if len(platBots) > 0 && platOnline == len(platBots) {
		platTone = sdui.ToneSuccess
	} else if platOnline > 0 {
		platTone = sdui.ToneWarning
	}
	rightChildren = append(rightChildren, sdui.Row(
		"im-plat-toolbar", 10, "space-between", "center",
		sdui.Row(
			"im-plat-actions", 8, "start", "center",
			sdui.UINode{
				ID:       "im-btn-qr",
				Kind:     sdui.NodeButton,
				ActionID: "open_qr",
				Props: map[string]any{
					"label":   sdui.Bi(meta.QRLabelZH, meta.QRLabelEN),
					"variant": "accent",
					"icon":    "qr_code",
				},
			},
			sdui.UINode{
				ID:       "im-btn-manual",
				Kind:     sdui.NodeButton,
				ActionID: "open_manual",
				Props: map[string]any{
					"label":   sdui.Bi("手动接入", "Manual Setup"),
					"variant": "secondary",
					"icon":    "key",
				},
			},
		),
		sdui.StatusPillL(
			"im-plat-count",
			sdui.Bi(fmt.Sprintf("%d / %d 在线", platOnline, len(platBots)), fmt.Sprintf("%d / %d online", platOnline, len(platBots))),
			platTone,
		),
	))

	// Expandable QR onboarding drawer.
	if uiSt.OpenDrawer == "qr" {
		rightChildren = append(rightChildren, b.renderQRDrawer(meta, qr))
	}
	// Expandable manual credentials drawer.
	if uiSt.OpenDrawer == "manual" {
		rightChildren = append(rightChildren, b.renderManualDrawer(meta, uiSt))
	}

	// Section header: 已接入的机器人
	rightChildren = append(rightChildren, sdui.Row(
		"im-bots-heading", 8, "space-between", "center",
		sdui.TextL("im-bots-title", sdui.Bi("已接入的机器人", "Connected Bots"), 13.5, "semibold", false, ""),
		sdui.TextL("im-bots-meta", sdui.Bi(meta.NameZH+" · "+meta.TransportZH, meta.NameEN+" · "+meta.TransportEN), 11.5, "regular", true, ""),
	))

	if len(platBots) == 0 {
		rightChildren = append(rightChildren, sdui.UINode{
			ID:   "im-empty-card",
			Kind: sdui.NodeCard,
			Props: map[string]any{
				"variant":   "tonal",
				"icon":      meta.Icon,
				"icon_size": 34.0,
				"title":     sdui.Bi("尚未接入 "+meta.NameZH+" 机器人", "No "+meta.NameEN+" bots connected"),
				"subtitle":  sdui.Bi("支持"+meta.TransportZH+"（无需公网 IP），可同时接入多个机器人并分别绑定独立工作区。", "Supports "+meta.TransportEN+" without public IP. Connect multiple bots with isolated workspaces."),
			},
			Children: []sdui.UINode{
				sdui.Row(
					"im-empty-acts", 8, "start", "center",
					sdui.UINode{
						ID:       "im-empty-qr",
						Kind:     sdui.NodeButton,
						ActionID: "open_qr",
						Props:    map[string]any{"label": sdui.Bi(meta.QRLabelZH, meta.QRLabelEN), "variant": "accent", "icon": "qr_code"},
					},
					sdui.UINode{
						ID:       "im-empty-manual",
						Kind:     sdui.NodeButton,
						ActionID: "open_manual",
						Props:    map[string]any{"label": sdui.Bi("手动填入凭据", "Enter Credentials"), "variant": "secondary", "icon": "key"},
					},
				),
			},
		})
	} else {
		for _, bot := range platBots {
			rightChildren = append(rightChildren, b.renderBotCard(meta, bot, uiSt))
		}
	}

	// Quick-start usage guide & slash command cheat sheet right on the main IM page.
	rightChildren = append(rightChildren, b.renderUsageGuideCard(meta))

	rightPane := sdui.Column("im-right-pane", 12, rightChildren...)
	return sdui.UINode{
		ID:   "im-split-workspace",
		Kind: sdui.NodeSplitPane,
		Props: map[string]any{
			"left_width": 176.0,
			"gap":        16.0,
		},
		Children: []sdui.UINode{leftRail, rightPane},
	}
}

func (b *imBridge) renderUsageGuideCard(meta PlatformMeta) sdui.UINode {
	quickTipZH, quickTipEN := platformUsageTip(meta.ID)
	extraNoteZH := "提示：发送任意文字或语音即可驱动本机智能体工作，在「活跃路由」可随时查看或解绑会话。"
	extraNoteEN := "Tip: Send any text or voice message to drive your local agent; manage bindings in Routes."
	if meta.ID == platformWeChat {
		extraNoteZH = "提示：若长期未使用导致微信返回 -14 凭据过期，点击上方「检查连接」确认后移除重扫即可。"
		extraNoteEN = "Tip: If WeChat returns -14 after long inactivity, click Check Connection, remove the bot, and re-scan."
	}

	cmdCell := func(cmdZH, cmdEN, tipZH, tipEN string) map[string]any {
		return map[string]any{
			"text":    sdui.Bi(cmdZH, cmdEN),
			"mono":    true,
			"weight":  "medium",
			"tone":    string(sdui.ToneAccent),
			"tooltip": sdui.Bi(tipZH, tipEN),
		}
	}
	descCell := func(zh, en string) map[string]any {
		return map[string]any{
			"text":    sdui.Bi(zh, en),
			"tooltip": sdui.Bi(zh, en),
		}
	}

	primaryRows := [][]any{
		{
			cmdCell("/帮助", "/help", "发送 /帮助 列出全部可用指令（兼容 /help）", "Send /help to list all commands"),
			descCell("查看全部可用指令", "Show all available bot commands"),
		},
		{
			cmdCell("/状态", "/status", "发送 /状态 验证机器人连通状态与工作区（兼容 /status）", "Send /status to verify health and workspace"),
			descCell("查看当前机器人、工作区、默认智能体与绑定会话", "Show bot status, workspace, agent, and bound thread"),
		},
		{
			cmdCell("/新建", "/new", "发送 /新建 开启新对话，保留历史记录（兼容 /new）", "Send /new to start a fresh thread"),
			descCell("开启全新对话（解绑旧上下文，保留历史记录）", "Start a new conversation while keeping history"),
		},
		{
			cmdCell("/项目 [目录路径]", "/ws [path]", "发送 /项目 查看目录，发送 /项目 /path 切换工作区（兼容 /ws）", "Send /ws to view or /ws <path> to switch workspace"),
			descCell("查看或切换该机器人的工作区目录", "View or switch this bot's workspace directory"),
		},
		{
			cmdCell("/智能体 [名称]", "/agent [name]", "发送 /智能体 查看可选列表，发送 /智能体 claude 切换（兼容 /agent、/模型）", "Send /agent to view or /agent <name> to switch"),
			descCell("查看或切换默认智能体（antigravity / claude / codex）", "View or switch default agent (antigravity/claude/codex)"),
		},
		{
			cmdCell("/会话", "/sessions", "发送 /会话 查看最近会话列表（兼容 /sessions）", "Send /sessions to list recent threads"),
			descCell("查看最近会话，发 /续接 <序号> 或 /会话 <序号> 可续接", "List recent threads; use /session <index> to resume"),
		},
		{
			cmdCell("/停止", "/stop", "发送 /停止 中止当前正在执行的任务（兼容 /stop）", "Send /stop to cancel the running task"),
			descCell("中止当前正在执行的任务", "Stop the currently running agent turn"),
		},
		{
			cmdCell("同意 / 拒绝", "approve / deny", "待确认工具调用时直接回复 同意 放行或 拒绝 拒绝（兼容 approve / deny）", "Reply approve or deny when tool approval is requested"),
			descCell("遇到需要确认的工具操作时，直接回复同意或拒绝", "Approve or deny pending tool confirmation prompts"),
		},
	}

	advancedRows := [][]any{
		{
			cmdCell("/续接 <序号>", "/session <index>", "例如发送 /续接 1 续接列表中的第 1 个会话（兼容 /session）", "e.g. /session 1 to bind the first session"),
			descCell("按序号或会话 ID 续接指定历史会话", "Bind chat to a specific session by index or ID"),
		},
		{
			cmdCell("/历史 [N]", "/history [N]", "例如发送 /历史 5 查看最近 5 条消息（兼容 /history）", "e.g. /history 5 for the latest 5 messages"),
			descCell("查看当前绑定会话最近 N 条消息（默认 3 条）", "Show latest N messages in the bound session"),
		},
		{
			cmdCell("/群消息 [N]", "/group [N]", "查看群聊最近采集的消息摘要（兼容 /group）", "Inspect recent captured group messages"),
			descCell("查看最近采集的群消息记录（用于按需总结）", "Inspect recent group messages for summaries"),
		},
		{
			cmdCell("/诊断", "/repair", "快速自检机器人权限与长连接状态（兼容 /repair）", "Self-check bot permissions and connection health"),
			descCell("检查当前机器人权限与通道连接健康", "Check bot permissions and transport health"),
		},
		{
			cmdCell("/解绑", "/clear", "解除当前聊天与 MyCode 会话的绑定（兼容 /clear）", "Unbind current chat from its MyCode thread"),
			descCell("解除当前聊天窗口与会话的绑定关系", "Unbind current chat session mapping"),
		},
	}

	return sdui.UINode{
		ID:   "im-guide-card",
		Kind: sdui.NodeCard,
		Props: map[string]any{
			"variant":    "tonal",
			"title":      sdui.Bi("使用指南与常用指令", "Usage Guide & Commands"),
			"subtitle":   sdui.Bi(quickTipZH, quickTipEN),
			"badge":      sdui.Bi("在聊天窗口发送", "Send in Chat"),
			"badge_tone": string(sdui.ToneAccent),
		},
		Children: []sdui.UINode{
			sdui.Inset(
				"im-guide-steps",
				sdui.TextL(
					"im-guide-step-1",
					sdui.Bi("1. 绑定完成后，先在对应聊天窗口发送 /状态 验证连通与工作区配置。", "1. After connecting, send /status in chat to verify connectivity and workspace."),
					12, "medium", false, "",
				),
				sdui.TextL(
					"im-guide-step-2",
					sdui.Bi("2. 直接发送文字、语音或文件即可触发本机智能体执行任务并自动回传结果。", "2. Send any text, voice, or file to run your local agent and receive replies."),
					12, "regular", false, "",
				),
				sdui.TextL(
					"im-guide-step-note",
					sdui.Bi(extraNoteZH, extraNoteEN),
					11.5, "regular", true, "",
				),
			),
			sdui.DataTableL(
				"im-guide-cmd-table",
				[]any{sdui.Bi("指令", "Command"), sdui.Bi("作用", "Description")},
				primaryRows,
				map[string]any{
					"column_weights": []any{1.05, 2.35},
					"compact":        true,
				},
			),
			sdui.Collapsible(
				"im-guide-more",
				sdui.Bi("更多进阶指令（/续接、/历史、/群消息、/诊断、/解绑）", "More Commands (/session, /history, /group, /repair, /clear)"),
				false,
				sdui.DataTableL(
					"im-guide-adv-table",
					[]any{sdui.Bi("指令", "Command"), sdui.Bi("作用", "Description")},
					advancedRows,
					map[string]any{
						"column_weights": []any{1.05, 2.35},
						"compact":        true,
					},
				),
			),
		},
	}
}

func platformUsageTip(p imPlatform) (zh, en string) {
	switch p {
	case platformWeChat:
		return "扫码确认后，在微信中打开新出现的机器人聊天窗口（非文件传输助手），发送以下指令或直接对话即可。",
			"After scanning, open the newly bound bot chat in WeChat and send commands or messages directly."
	case platformFeishu:
		return "在飞书中私聊已接入机器人，或在群聊中 @机器人 发送指令或问题，结果将自动回传到原会话。",
			"DM the connected bot in Feishu or @mention it in a group chat to start working."
	case platformDingTalk:
		return "在钉钉单聊机器人或群聊中 @机器人 发送消息，即可远程驱动本机智能体在绑定工作区中执行任务。",
			"Message the bot directly or @mention it in a DingTalk group to run tasks in its bound workspace."
	case platformWeCom:
		return "在企业微信中打开智能机器人单聊或群聊 @机器人，发送指令或任务描述即可实时交互。",
			"Open a direct chat with the WeCom bot or @mention it in a group to interact."
	case platformQQ:
		return "在 QQ 频道、群聊 @机器人 或私聊中发送消息，即可远程驱动本机智能体并自动回传结果。",
			"Message or @mention your QQ bot to drive your local MyCode agent."
	case platformSlack:
		return "在 Slack 中直接私信 Bot 或在频道中 @Bot，支持 Socket Mode 免公网实时回传进度与结果。",
			"DM the bot or @mention it in a Slack channel via Socket Mode."
	case platformTelegram:
		return "在 Telegram 中打开对应 Bot 对话窗口，发送 /状态 验证连通后即可随时发文字或文件交互。",
			"Open your Telegram bot chat, send /status to verify, then chat or upload files directly."
	case platformDiscord:
		return "在 Discord 私信 Bot 或在服务器频道中 @Bot，即可触发本机工作区智能体并实时回传回复。",
			"DM the bot or @mention it in a Discord server channel to interact."
	case platformWhatsApp:
		return "在已连接的 WhatsApp 会话中发送消息或指令，即可远程驱动本机 MyCode 智能体工作。",
			"Send messages or slash commands in your linked WhatsApp chat to drive MyCode."
	default:
		return "在已绑定的 IM 机器人聊天窗口中发送以下指令或任意消息，即可远程控制本机 MyCode。",
			"Send the commands below or any message in your connected IM bot chat."
	}
}

func (b *imBridge) renderQRDrawer(meta PlatformMeta, qr *QRSession) sdui.UINode {
	badgeTxt := sdui.Bi("等待扫码", "Waiting")
	badgeTone := sdui.ToneAccent
	msg := sdui.Bi("正在生成扫码会话…", "Preparing QR code…")
	if qr != nil {
		if qr.StatusMessage != "" {
			msg = sdui.Bi(qr.StatusMessage, qr.StatusMessage)
		}
		switch qr.State {
		case "scanned":
			badgeTxt = sdui.Bi("已扫码待确认", "Scanned")
			badgeTone = sdui.ToneWarning
		case "confirmed":
			badgeTxt = sdui.Bi("绑定成功", "Connected")
			badgeTone = sdui.ToneSuccess
		case "expired":
			badgeTxt = sdui.Bi("已过期", "Expired")
			badgeTone = sdui.ToneWarning
		case "error":
			badgeTxt = sdui.Bi("请改用手动接入或重试", "Retry / Manual")
			badgeTone = sdui.ToneDanger
		default:
			if qr.ManualMode {
				badgeTxt = sdui.Bi("快捷向导", "Quick Setup")
			}
		}
	}

	var children []sdui.UINode
	if qr != nil && qr.QRDataURI != "" {
		children = append(children, sdui.Inset(
			"im-qr-box",
			sdui.Row(
				"im-qr-row", 14, "start", "center",
				sdui.Image("im-qr-img", qr.QRDataURI, map[string]any{
					"width":  156.0,
					"height": 156.0,
					"radius": 10.0,
					"alt":    meta.NameEN + " QR",
				}, ""),
				sdui.Column(
					"im-qr-guide", 8,
					sdui.TextL("im-qr-msg", msg, 12.5, "medium", false, ""),
					sdui.TextL("im-qr-url", sdui.Bi("入口地址："+truncateText(qr.QRURL, 68), "URL: "+truncateText(qr.QRURL, 68)), 11, "regular", true, ""),
					sdui.Row(
						"im-qr-btns", 8, "start", "center",
						sdui.UINode{
							ID:       "im-qr-refresh",
							Kind:     sdui.NodeButton,
							ActionID: "refresh_qr",
							Props:    map[string]any{"label": sdui.Bi("刷新二维码", "Refresh QR"), "variant": "secondary", "icon": "refresh"},
						},
						sdui.UINode{
							ID:       "im-qr-to-manual",
							Kind:     sdui.NodeButton,
							ActionID: "open_manual",
							Props:    map[string]any{"label": sdui.Bi("切换手动接入", "Switch to Manual"), "variant": "ghost"},
						},
						sdui.UINode{
							ID:       "im-qr-close",
							Kind:     sdui.NodeButton,
							ActionID: "close_drawer",
							Props:    map[string]any{"label": sdui.Bi("收起", "Close"), "variant": "ghost"},
						},
					),
				),
			),
		))
	} else {
		children = append(children,
			sdui.TextL("im-qr-err", msg, 12.5, "regular", false, sdui.ToneWarning),
			sdui.Row(
				"im-qr-err-acts", 8, "start", "center",
				sdui.UINode{ID: "im-qr-retry", Kind: sdui.NodeButton, ActionID: "refresh_qr", Props: map[string]any{"label": sdui.Bi("重新生成", "Retry"), "variant": "secondary"}},
				sdui.UINode{ID: "im-qr-manual", Kind: sdui.NodeButton, ActionID: "open_manual", Props: map[string]any{"label": sdui.Bi("手动接入", "Manual Setup"), "variant": "accent"}},
				sdui.UINode{ID: "im-qr-cancel", Kind: sdui.NodeButton, ActionID: "close_drawer", Props: map[string]any{"label": sdui.Bi("收起", "Close"), "variant": "ghost"}},
			),
		)
	}

	if qr != nil && qr.ManifestJSON != "" {
		children = append(children, sdui.UINode{
			ID:   "im-slack-manifest",
			Kind: sdui.NodeCodeBlock,
			Props: map[string]any{
				"language": "Slack App Manifest (JSON)",
				"code":     qr.ManifestJSON,
				"copyable": true,
			},
		})
	}

	return sdui.UINode{
		ID:   "im-qr-drawer",
		Kind: sdui.NodeCard,
		Props: map[string]any{
			"variant":    "tonal",
			"icon":       meta.Icon,
			"icon_size":  28.0,
			"title":      sdui.Bi(meta.NameZH+" · "+meta.QRLabelZH, meta.NameEN+" · "+meta.QRLabelEN),
			"subtitle":   sdui.Bi("通道方式："+meta.TransportZH+"（免公网 IP）", "Transport: "+meta.TransportEN),
			"badge":      badgeTxt,
			"badge_tone": string(badgeTone),
			"badge_dot":  true,
		},
		Children: children,
	}
}

func (b *imBridge) renderManualDrawer(meta PlatformMeta, uiSt uiState) sdui.UINode {
	fields := []sdui.UINode{
		{
			ID:      "im-m-alias",
			Kind:    sdui.NodeInput,
			BindKey: "m_alias",
			Props: map[string]any{
				"label":       sdui.Bi("机器人名称（可选）", "Bot Name (Optional)"),
				"placeholder": sdui.Bi("例如：代码评审助手 / 研发小助手", "e.g. Code Review Bot"),
				"value":       uiSt.ManualAlias,
			},
		},
	}
	if meta.IDLabelZH != "" {
		fields = append(fields, sdui.UINode{
			ID:      "im-m-appid",
			Kind:    sdui.NodeInput,
			BindKey: "m_appid",
			Props: map[string]any{
				"label":       sdui.Bi(meta.IDLabelZH, meta.IDLabelEN),
				"placeholder": meta.IDPlaceholder,
				"value":       uiSt.ManualAppID,
			},
		})
	}
	if meta.SecretLabelZH != "" {
		fields = append(fields, sdui.UINode{
			ID:      "im-m-secret",
			Kind:    sdui.NodeSecretInput,
			BindKey: "m_secret",
			Props: map[string]any{
				"label":       sdui.Bi(meta.SecretLabelZH, meta.SecretLabelEN),
				"placeholder": "••••••••••••",
				"value":       uiSt.ManualSecret,
			},
		})
	}
	if meta.ExtraLabelZH != "" {
		fields = append(fields, sdui.UINode{
			ID:      "im-m-extra",
			Kind:    sdui.NodeInput,
			BindKey: "m_extra",
			Props: map[string]any{
				"label":       sdui.Bi(meta.ExtraLabelZH, meta.ExtraLabelEN),
				"placeholder": meta.ExtraHint,
				"value":       uiSt.ManualExtra,
			},
		})
	}
	fields = append(fields, sdui.UINode{
		ID:      "im-m-ws",
		Kind:    sdui.NodeInput,
		BindKey: "m_workspace",
		Props: map[string]any{
			"label":        sdui.Bi("绑定工作区目录（可选）", "Workspace Directory (Optional)"),
			"placeholder":  sdui.Bi("留空使用轻量工作区，或点击右侧选择目录", "Optional local repository path"),
			"picker":       "folder",
			"browse_label": sdui.Bi("选择目录", "Choose Folder"),
			"value":        uiSt.ManualWorkspace,
		},
	})
	fields = append(fields, sdui.Row(
		"im-m-actions", 8, "end", "center",
		sdui.UINode{
			ID:       "im-m-cancel",
			Kind:     sdui.NodeButton,
			ActionID: "close_drawer",
			Props:    map[string]any{"label": sdui.Bi("取消", "Cancel"), "variant": "ghost"},
		},
		sdui.UINode{
			ID:       "im-m-submit",
			Kind:     sdui.NodeButton,
			ActionID: "submit_manual",
			Props:    map[string]any{"label": sdui.Bi("校验并接入", "Connect Bot"), "variant": "accent", "icon": "check_circle"},
		},
	))

	return sdui.UINode{
		ID:   "im-manual-drawer",
		Kind: sdui.NodeCard,
		Props: map[string]any{
			"variant":   "tonal",
			"icon":      meta.Icon,
			"icon_size": 28.0,
			"title":     sdui.Bi("手动接入 · "+meta.NameZH, "Manual Setup · "+meta.NameEN),
			"subtitle":  sdui.Bi("凭据将安全持久化在 MyCode 本地存储中，支持同渠道多机器人独立运行。", "Credentials are persisted securely in local MyCode plugin storage."),
		},
		Children: fields,
	}
}

func (b *imBridge) renderBotCard(meta PlatformMeta, bot BotConfig, uiSt uiState) sdui.UINode {
	st := b.getBotStatus(bot.ID)
	statusText := sdui.Bi("运行正常", "Running")
	statusTone := sdui.ToneSuccess
	switch st.State {
	case "connecting":
		statusText = sdui.Bi("连接中", "Connecting")
		statusTone = sdui.ToneWarning
	case "error":
		statusText = sdui.Bi("连接异常", "Error")
		statusTone = sdui.ToneDanger
	case "stopped":
		statusText = sdui.Bi("已暂停", "Paused")
		statusTone = sdui.ToneNeutral
	}

	credSource := bot.AppID
	if credSource == "" {
		credSource = bot.Secret
	}
	maskedID := maskCredential(credSource)
	if st.BotIdentity != "" && !strings.Contains(st.BotIdentity, "就绪") {
		maskedID = st.BotIdentity
	}

	transport := bot.Transport
	if transport == "" {
		transport = meta.TransportZH
	}
	lastChecked := "尚未检查"
	if !st.LastChecked.IsZero() {
		lastChecked = st.LastChecked.Local().Format("15:04:05")
	}

	wsDisplay := strings.TrimSpace(bot.WorkspaceDir)
	wsMuted := false
	if wsDisplay == "" {
		wsDisplay = "未绑定目录（默认轻量工作区）"
		wsMuted = true
	}

	children := []sdui.UINode{
		// 2-column inset status boxes matching dsh-im: [消息通道] | [最近检查]
		sdui.Grid(
			"im-bot-grid-"+bot.ID, 2, 10,
			sdui.Inset(
				"im-bot-tr-"+bot.ID,
				sdui.TextL("im-bot-tr-lbl-"+bot.ID, sdui.Bi("消息通道", "Transport"), 11, "regular", true, ""),
				sdui.TextL("im-bot-tr-val-"+bot.ID, sdui.Bi(transport, transport), 13, "semibold", false, ""),
			),
			sdui.Inset(
				"im-bot-ck-"+bot.ID,
				sdui.TextL("im-bot-ck-lbl-"+bot.ID, sdui.Bi("最近检查", "Last Checked"), 11, "regular", true, ""),
				sdui.UINode{
					ID:   "im-bot-ck-val-" + bot.ID,
					Kind: sdui.NodeText,
					Props: map[string]any{
						"text":   lastChecked,
						"size":   13.0,
						"weight": "semibold",
						"mono":   true,
					},
				},
			),
		),
		// Workspace binding inset bar matching dsh-im: 当前工作区 + 选择目录
		sdui.Inset(
			"im-bot-ws-"+bot.ID,
			sdui.Row(
				"im-bot-ws-hdr-"+bot.ID, 8, "space-between", "center",
				sdui.TextL("im-bot-ws-lbl-"+bot.ID, sdui.Bi("当前工作区", "Workspace"), 11, "regular", true, ""),
				sdui.UINode{
					ID:       "im-bot-ws-pick-" + bot.ID,
					Kind:     sdui.NodeButton,
					ActionID: "set_ws:" + bot.ID,
					BindKey:  "ws_pick_" + bot.ID,
					Props: map[string]any{
						"label":   sdui.Bi("选择目录", "Choose Folder"),
						"variant": "link",
						"picker":  "folder",
					},
				},
			),
			sdui.UINode{
				ID:   "im-bot-ws-path-" + bot.ID,
				Kind: sdui.NodeText,
				Props: map[string]any{
					"text":        wsDisplay,
					"size":        12.5,
					"weight":      "medium",
					"mono":        !wsMuted,
					"muted":       wsMuted,
					"single_line": true,
				},
			},
		),
	}

	if st.LastError != "" {
		children = append(children, sdui.TextL(
			"im-bot-err-"+bot.ID,
			sdui.Bi("诊断提示："+st.LastError, "Error: "+st.LastError),
			11.5, "regular", false, sdui.ToneDanger,
		))
	}

	// Footer actions row: [更多设置] [暂停/启动]  ...  [检查连接] [移除接入]
	runLabel := sdui.Bi("暂停", "Pause")
	if !bot.Enabled {
		runLabel = sdui.Bi("启动", "Start")
	}
	var rightBtns []sdui.UINode
	rightBtns = append(rightBtns, sdui.UINode{
		ID:       "im-bot-check-" + bot.ID,
		Kind:     sdui.NodeButton,
		ActionID: "check_bot:" + bot.ID,
		Props:    map[string]any{"label": sdui.Bi("检查连接", "Check Connection"), "variant": "secondary"},
	})
	if uiSt.ConfirmRemoveID == bot.ID {
		rightBtns = append(rightBtns,
			sdui.UINode{
				ID:       "im-bot-rm-ok-" + bot.ID,
				Kind:     sdui.NodeButton,
				ActionID: "confirm_remove:" + bot.ID,
				Props:    map[string]any{"label": sdui.Bi("确认移除", "Confirm Remove"), "variant": "danger_outline"},
			},
			sdui.UINode{
				ID:       "im-bot-rm-no-" + bot.ID,
				Kind:     sdui.NodeButton,
				ActionID: "cancel_remove",
				Props:    map[string]any{"label": sdui.Bi("取消", "Cancel"), "variant": "ghost"},
			},
		)
	} else {
		rightBtns = append(rightBtns, sdui.UINode{
			ID:       "im-bot-rm-" + bot.ID,
			Kind:     sdui.NodeButton,
			ActionID: "ask_remove:" + bot.ID,
			Props:    map[string]any{"label": sdui.Bi("移除接入", "Remove"), "variant": "danger_outline"},
		})
	}

	children = append(children, sdui.Row(
		"im-bot-foot-"+bot.ID, 8, "space-between", "center",
		sdui.Row(
			"im-bot-left-acts-"+bot.ID, 6, "start", "center",
			sdui.UINode{
				ID:       "im-bot-cfg-btn-" + bot.ID,
				Kind:     sdui.NodeButton,
				ActionID: "toggle_bot_cfg:" + bot.ID,
				Props:    map[string]any{"label": sdui.Bi("更多设置", "Settings"), "variant": "ghost", "icon": "settings"},
			},
			sdui.UINode{
				ID:       "im-bot-run-btn-" + bot.ID,
				Kind:     sdui.NodeButton,
				ActionID: "toggle_bot_run:" + bot.ID,
				Props:    map[string]any{"label": runLabel, "variant": "ghost", "icon": "power"},
			},
		),
		sdui.Row("im-bot-right-acts-"+bot.ID, 8, "end", "center", rightBtns...),
	))

	// Inline expandable per-bot "更多设置" panel (agent, reply format, DM/Group access policy, allowlists).
	if uiSt.ExpandedBotID == bot.ID {
		children = append(children, sdui.Divider("im-bot-cfg-div-"+bot.ID), b.renderBotSettingsPanel(bot))
	}

	return sdui.UINode{
		ID:   "im-bot-card-" + bot.ID,
		Kind: sdui.NodeCard,
		Props: map[string]any{
			"variant":       "tonal",
			"icon":          meta.Icon,
			"icon_size":     34.0,
			"title":         bot.Name,
			"subtitle":      maskedID,
			"subtitle_mono": true,
			"badge":         statusText,
			"badge_tone":    string(statusTone),
			"badge_dot":     true,
		},
		Children: children,
	}
}

func (b *imBridge) renderBotSettingsPanel(bot BotConfig) sdui.UINode {
	p := "bcfg_" + bot.ID + "_"
	return sdui.Column(
		"im-bot-cfg-"+bot.ID, 10,
		sdui.UINode{
			ID:      "im-cfg-name-" + bot.ID,
			Kind:    sdui.NodeInput,
			BindKey: p + "name",
			Props:   map[string]any{"label": sdui.Bi("机器人名称", "Display Name"), "value": bot.Name},
		},
		sdui.Select(
			"im-cfg-agent-"+bot.ID, p+"agent",
			sdui.Bi("默认智能体", "Default Agent"),
			[]any{"Claude", "Codex", "Antigravity", "Gemini", "OpenCode"},
			indexOfStr(agentOptions, bot.Agent), "",
		),
		sdui.Select(
			"im-cfg-fmt-"+bot.ID, p+"reply_format",
			sdui.Bi("回复格式", "Reply Format"),
			[]any{sdui.Bi("流式原位更新", "Streaming Edit"), sdui.Bi("交互卡片", "Interactive Card"), sdui.Bi("纯文本分段", "Plain Text")},
			indexOfStr(replyFormatOptions, bot.ReplyFormat), "",
		),
		sdui.Select(
			"im-cfg-dm-"+bot.ID, p+"dm_mode",
			sdui.Bi("私聊访问策略", "DM Access Policy"),
			[]any{sdui.Bi("开放私聊", "Open"), sdui.Bi("仅白名单（推荐）", "Allowlist"), sdui.Bi("仅本人自聊", "Self Chat Only")},
			indexOfStr(dmModeOptions, bot.Access.DMMode), "",
		),
		sdui.Select(
			"im-cfg-grp-"+bot.ID, p+"group_mode",
			sdui.Bi("群聊响应策略", "Group Response Policy"),
			[]any{sdui.Bi("仅 @机器人时触发", "Mention Only"), sdui.Bi("响应全部群消息", "All Messages"), sdui.Bi("禁用群聊", "Disabled")},
			indexOfStr(groupModeOptions, bot.Access.GroupMode), "",
		),
		sdui.UINode{
			ID:      "im-cfg-dm-list-" + bot.ID,
			Kind:    sdui.NodeInput,
			BindKey: p + "dm_allow",
			Props: map[string]any{
				"label":       sdui.Bi("私聊白名单用户 ID（逗号分隔）", "DM Allowlist IDs (comma-separated)"),
				"placeholder": sdui.Bi("例如：ou_xxx, 123456789", "e.g. ou_xxx, 123456789"),
				"value":       strings.Join(bot.Access.DMAllowlist, ", "),
			},
		},
		sdui.UINode{
			ID:      "im-cfg-grp-list-" + bot.ID,
			Kind:    sdui.NodeInput,
			BindKey: p + "grp_allow",
			Props: map[string]any{
				"label":       sdui.Bi("群聊白名单群 ID（留空表示不限群）", "Group Allowlist IDs (blank = all)"),
				"placeholder": sdui.Bi("例如：oc_xxx, -100123456", "e.g. oc_xxx, -100123456"),
				"value":       strings.Join(bot.Access.GroupAllowlist, ", "),
			},
		},
		sdui.UINode{
			ID:      "im-cfg-cmd-list-" + bot.ID,
			Kind:    sdui.NodeInput,
			BindKey: p + "cmd_allow",
			Props: map[string]any{
				"label":       sdui.Bi("命令权限白名单（留空表示开放全部内置指令）", "Command Allowlist (blank = all)"),
				"placeholder": sdui.Bi("帮助, 状态, 新建, 停止, 项目, 会话, 历史", "help, status, new, stop, ws, sessions, history"),
				"value":       strings.Join(bot.Access.CommandAllowlist, ", "),
			},
		},
		sdui.Switch(
			"im-cfg-appr-"+bot.ID, p+"forward_approvals",
			"将绑定会话的工具审批转发到 IM",
			bot.ForwardApprovals, "",
		),
		sdui.Row(
			"im-cfg-save-row-"+bot.ID, 8, "end", "center",
			sdui.UINode{
				ID:       "im-cfg-save-" + bot.ID,
				Kind:     sdui.NodeButton,
				ActionID: "save_bot_cfg:" + bot.ID,
				Props:    map[string]any{"label": sdui.Bi("保存机器人设置", "Save Bot Settings"), "variant": "accent"},
			},
		),
	)
}

func (b *imBridge) renderRoutesTab(routes []ActiveRoute, st bridgeStats) sdui.UINode {
	rows := make([][]any, 0, len(routes))
	for _, r := range routes {
		meta := platformMetaByID(r.Channel)
		rows = append(rows, []any{
			map[string]any{"text": meta.NameZH, "badge": true, "tone": string(sdui.ToneAccent)},
			map[string]any{"text": r.ChatID, "mono": true},
			map[string]any{"text": r.ThreadID, "mono": true, "muted": true},
			map[string]any{"text": r.LastActivity.Local().Format("15:04:05"), "mono": true, "muted": true},
		})
	}
	var children []sdui.UINode
	children = append(children,
		sdui.Grid("im-rt-kpis", 3, 10,
			sdui.KpiL("im-rt-k1", sdui.Bi("活跃路由会话", "Active Routes"), fmt.Sprintf("%d", len(routes)), sdui.Bi("重启后自动恢复", "Persisted in KV"), sdui.ToneAccent),
			sdui.KpiL("im-rt-k2", sdui.Bi("已隔离桌面对话", "Desktop Turns Isolated"), fmt.Sprintf("%d", st.SkippedLocal), sdui.Bi("ACTIVE_ROUTES 防止群聊刷屏", "Zero desktop leakage"), sdui.ToneSuccess),
			sdui.KpiL("im-rt-k3", sdui.Bi("消息收发计数", "Messages"), fmt.Sprintf("%d / %d", st.InboundCount, st.OutboundCount), sdui.Bi("入站 / 出站", "Inbound / Outbound"), sdui.ToneNeutral),
		),
		sdui.CardL(
			"im-rt-card",
			sdui.Bi("会话路由绑定列表", "Active Chat-to-Thread Bindings"),
			sdui.Bi("仅由外部 IM 发起或通过 /续接 绑定的对话会向对应聊天窗口回传结果", "Only IM-bound threads deliver replies back externally"),
			fmt.Sprintf("%d", len(routes)),
			sdui.ToneNeutral,
			sdui.DataTableL(
				"im-rt-table",
				[]any{sdui.Bi("渠道", "Channel"), sdui.Bi("聊天 ID", "Chat ID"), sdui.Bi("MyCode 会话 ID", "Thread ID"), sdui.Bi("最近活跃", "Last Active")},
				rows,
				map[string]any{"empty_text": sdui.Bi("当前暂无活跃 IM 会话路由，向任意已连接机器人发送消息即可自动建立绑定。", "No active IM routes yet. Send a message to any connected bot to create one.")},
			),
		),
	)
	if len(routes) > 0 {
		var unbindBtns []sdui.UINode
		for i, r := range routes {
			if i >= 6 {
				break
			}
			unbindBtns = append(unbindBtns, sdui.UINode{
				ID:       "im-unbind-" + r.ThreadID,
				Kind:     sdui.NodeButton,
				ActionID: "unbind:" + r.ThreadID,
				Props:    map[string]any{"label": sdui.Bi("解绑 "+truncateText(r.ThreadID, 14), "Unbind "+truncateText(r.ThreadID, 14)), "variant": "secondary"},
			})
		}
		children = append(children, sdui.Row("im-rt-unbind-row", 6, "start", "center", unbindBtns...))
	}
	return sdui.Column("im-routes-tab", 12, children...)
}

func (b *imBridge) renderHistoryAndDeferredTab() sdui.UINode {
	b.mu.RLock()
	hist := append([]GroupMessageRecord(nil), b.groupHistory...)
	b.mu.RUnlock()
	deferred := b.listDeferred()

	if len(hist) > 20 {
		hist = hist[len(hist)-20:]
	}
	histRows := make([][]any, 0, len(hist))
	for i := len(hist) - 1; i >= 0; i-- {
		h := hist[i]
		who := h.SenderName
		if who == "" {
			who = h.SenderID
		}
		histRows = append(histRows, []any{
			map[string]any{"text": platformMetaByID(h.Platform).NameZH, "badge": true},
			map[string]any{"text": truncateText(h.GroupID, 16), "mono": true},
			map[string]any{"text": who},
			map[string]any{"text": truncateText(h.Text, 48)},
			map[string]any{"text": h.Timestamp.Local().Format("01-02 15:04"), "mono": true, "muted": true},
		})
	}

	defRows := make([][]any, 0, len(deferred))
	pendingCount := 0
	for _, d := range deferred {
		if d.State == "pending" {
			pendingCount++
		}
		tone := sdui.ToneNeutral
		switch d.State {
		case "delivered":
			tone = sdui.ToneSuccess
		case "pending":
			tone = sdui.ToneWarning
		case "failed":
			tone = sdui.ToneDanger
		}
		defRows = append(defRows, []any{
			map[string]any{"text": platformMetaByID(d.Platform).NameZH, "badge": true},
			map[string]any{"text": truncateText(d.ChatID, 16), "mono": true},
			map[string]any{"text": d.State, "badge": true, "tone": string(tone)},
			map[string]any{"text": fmt.Sprintf("%d / %d", d.Attempts, d.MaxAttempts), "mono": true},
			map[string]any{"text": truncateText(d.LastError, 36), "muted": true},
		})
	}

	return sdui.Column(
		"im-history-tab", 12,
		sdui.CardL(
			"im-deferred-card",
			sdui.Bi("超时与失败补发队列（Deferred Outbox）", "Deferred Delivery Outbox"),
			sdui.Bi("当消息发送失败或超时时自动后台重试补发（默认最多 3 次），切会话自动取消防止串发。", "Retries failed or timed-out replies automatically without duplicating across switched sessions."),
			fmt.Sprintf("%d 待重试", pendingCount),
			sdui.ToneWarning,
			sdui.Row(
				"im-def-acts", 8, "end", "center",
				sdui.UINode{
					ID:       "im-def-sweep",
					Kind:     sdui.NodeButton,
					ActionID: "sweep_deferred",
					Props:    map[string]any{"label": sdui.Bi("立即重试补发", "Retry Pending Now"), "variant": "secondary", "icon": "refresh"},
				},
			),
			sdui.DataTableL(
				"im-def-table",
				[]any{sdui.Bi("渠道", "Channel"), sdui.Bi("聊天 ID", "Chat ID"), sdui.Bi("状态", "State"), sdui.Bi("尝试次数", "Attempts"), sdui.Bi("备注", "Note")},
				defRows,
				map[string]any{"empty_text": sdui.Bi("补发队列为空，全部消息均已顺利送达。", "Outbox is empty — all replies delivered.")},
			),
		),
		sdui.CardL(
			"im-grp-hist-card",
			sdui.Bi("群消息记录采集（最近 20 条）", "Captured Group History (Latest 20)"),
			sdui.Bi("仅保存实际收到的群消息以便 @ 机器人时按需总结上下文，按全局保留天数自动滚动清理。", "Rolling buffer of received group messages for on-demand @mention summaries."),
			fmt.Sprintf("%d 条", len(hist)),
			sdui.ToneNeutral,
			sdui.DataTableL(
				"im-grp-hist-table",
				[]any{sdui.Bi("渠道", "Channel"), sdui.Bi("群 ID", "Group"), sdui.Bi("发送者", "Sender"), sdui.Bi("内容", "Content"), sdui.Bi("时间", "Time")},
				histRows,
				map[string]any{"empty_text": sdui.Bi("暂无群聊消息采集记录。", "No group messages captured yet.")},
			),
		),
	)
}

func (b *imBridge) renderGlobalSettingsTab(gs GlobalSettings) sdui.UINode {
	return sdui.UINode{
		ID:   "im-global-card",
		Kind: sdui.NodeCard,
		Props: map[string]any{
			"variant":  "tonal",
			"title":    sdui.Bi("全局通用设置", "Global Channel Settings"),
			"subtitle": sdui.Bi("应用于全部新建机器人的默认值与可靠性保护策略；桌面端已自动免密直连本机工作台。", "Defaults and reliability guards applied across all bots. Desktop bridge connects automatically."),
		},
		Children: []sdui.UINode{
			sdui.Select(
				"im-g-agent", "g_default_agent",
				sdui.Bi("全局默认智能体", "Default Agent Provider"),
				[]any{"Claude", "Codex", "Antigravity", "Gemini", "OpenCode"},
				indexOfStr(agentOptions, gs.DefaultAgent), "",
			),
			{
				ID:      "im-g-ws",
				Kind:    sdui.NodeInput,
				BindKey: "g_default_workspace",
				Props: map[string]any{
					"label":        sdui.Bi("默认工作区目录（新建机器人未指定时使用）", "Default Workspace Directory"),
					"placeholder":  sdui.Bi("留空则默认使用轻量对话工作区", "Blank = quick workspace"),
					"picker":       "folder",
					"browse_label": sdui.Bi("选择目录", "Choose Folder"),
					"value":        gs.DefaultWorkspace,
				},
			},
			{
				ID:      "im-g-bubble",
				Kind:    sdui.NodeInput,
				BindKey: "g_max_bubble",
				Props: map[string]any{
					"label": sdui.Bi("单条回复气泡最大字符数（默认 3800）", "Max Characters per Reply Bubble"),
					"value": strconv.Itoa(gs.MaxBubbleChars),
				},
			},
			{
				ID:      "im-g-days",
				Kind:    sdui.NodeInput,
				BindKey: "g_hist_days",
				Props: map[string]any{
					"label": sdui.Bi("群消息记录滚动保留天数（默认 14 天）", "Group History Retention (Days)"),
					"value": strconv.Itoa(gs.GroupHistoryDays),
				},
			},
			sdui.Switch("im-g-hide-tools", "g_hide_tools", "隐藏误入回复正文的工具调用标记（如 <function_calls>）", gs.HideToolCallTags, ""),
			sdui.Switch("im-g-hist-on", "g_hist_on", "开启群聊消息采集（保存收到的群消息供 @ 总结，不自动回复）", gs.GroupHistoryEnabled, ""),
			sdui.Switch("im-g-appr", "g_forward_appr", "默认将绑定会话的工具审批转发到 IM 聊天窗口", gs.ForwardApprovals, ""),
			sdui.Collapsible(
				"im-g-adv",
				sdui.Bi("高级：自定义远程 MyCode 服务地址（桌面端通常无需填写）", "Advanced: Custom Remote MyCode Server Override"),
				false,
				sdui.UINode{
					ID:      "im-g-srv-url",
					Kind:    sdui.NodeInput,
					BindKey: "g_server_url",
					Props:   map[string]any{"label": sdui.Bi("MyCode 服务地址", "MyCode Server URL"), "value": gs.MyCodeServerURL},
				},
				sdui.UINode{
					ID:      "im-g-srv-tok",
					Kind:    sdui.NodeSecretInput,
					BindKey: "g_server_token",
					Props:   map[string]any{"label": sdui.Bi("MyCode API Token", "MyCode API Token"), "value": gs.MyCodeToken},
				},
			),
			sdui.Row(
				"im-g-save-row", 8, "end", "center",
				sdui.UINode{
					ID:       "im-g-save",
					Kind:     sdui.NodeButton,
					ActionID: "save_global",
					Props:    map[string]any{"label": sdui.Bi("保存全局设置", "Save Global Settings"), "variant": "accent"},
				},
			),
		},
	}
}

// ==================== UI EVENT ROUTER ====================

func (b *imBridge) handleUIEvent(ctx context.Context, ev sdui.UIEvent) *sdui.UIResponse {
	viewReq := sdui.ViewRequest{Kind: "settings", Route: "channels"}
	if strings.HasPrefix(ev.ViewID, "page:") {
		viewReq = sdui.ViewRequest{Kind: "page", Route: "im-channels"}
	}
	var toast *sdui.ToastMessage

	strVal := func(key string) string {
		if ev.FormValues == nil {
			return ""
		}
		if v, ok := ev.FormValues[key].(string); ok {
			return strings.TrimSpace(v)
		}
		return ""
	}
	intVal := func(key string, fallback int) int {
		if ev.FormValues == nil {
			return fallback
		}
		switch v := ev.FormValues[key].(type) {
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
	boolVal := func(key string, fallback bool) bool {
		if ev.FormValues == nil {
			return fallback
		}
		if v, ok := ev.FormValues[key].(bool); ok {
			return v
		}
		return fallback
	}

	switch {
	case ev.ActionID == "switch_tab":
		tabs := []string{"bots", "routes", "history", "global"}
		idx := intVal("im_active_tab", 0)
		if idx >= 0 && idx < len(tabs) {
			b.mu.Lock()
			b.ui.ActiveTab = tabs[idx]
			b.mu.Unlock()
		}

	case strings.HasPrefix(ev.ActionID, "select_platform:"):
		p := imPlatform(strings.TrimPrefix(ev.ActionID, "select_platform:"))
		if isValidPlatform(p) {
			b.cancelActiveQR()
			b.mu.Lock()
			b.ui.SelectedPlatform = p
			b.ui.OpenDrawer = ""
			b.ui.ConfirmRemoveID = ""
			b.mu.Unlock()
		}

	case ev.ActionID == "open_qr", ev.ActionID == "refresh_qr":
		b.mu.Lock()
		p := b.ui.SelectedPlatform
		b.ui.OpenDrawer = "qr"
		b.mu.Unlock()
		b.startQRSession(ctx, p)

	case ev.ActionID == "open_manual":
		b.cancelActiveQR()
		b.mu.Lock()
		b.ui.OpenDrawer = "manual"
		b.ui.ManualAlias = ""
		b.ui.ManualAppID = ""
		b.ui.ManualSecret = ""
		b.ui.ManualExtra = platformMetaByID(b.ui.SelectedPlatform).DefaultDomain
		b.ui.ManualWorkspace = b.global.DefaultWorkspace
		b.mu.Unlock()

	case ev.ActionID == "close_drawer":
		b.cancelActiveQR()
		b.mu.Lock()
		b.ui.OpenDrawer = ""
		b.mu.Unlock()

	case ev.ActionID == "submit_manual":
		b.mu.RLock()
		p := b.ui.SelectedPlatform
		defAgent := b.global.DefaultAgent
		defAppr := b.global.ForwardApprovals
		b.mu.RUnlock()
		meta := platformMetaByID(p)
		alias := strVal("m_alias")
		appID := strVal("m_appid")
		secret := strVal("m_secret")
		extra := strVal("m_extra")
		ws := strVal("m_workspace")

		if appID == "" && secret == "" {
			toast = sdui.ToastBi("请至少填写机器人凭据（App ID / Bot Token）", "Please enter bot credentials", sdui.ToneWarning)
			break
		}
		if alias == "" {
			alias = meta.NameZH + "机器人"
		}
		transport := meta.TransportZH
		if p == platformFeishu && (strings.HasPrefix(appID, "http://") || strings.HasPrefix(appID, "https://")) {
			transport = "Webhook"
		}
		bot := b.upsertBot(ctx, BotConfig{
			Platform:         p,
			Name:             alias,
			Enabled:          true,
			AppID:            appID,
			Secret:           secret,
			Extra:            extra,
			Transport:        transport,
			WorkspaceDir:     ws,
			Agent:            defAgent,
			ReplyFormat:      "stream",
			ForwardApprovals: defAppr,
			Access:           defaultAccessPolicy(p),
		})
		res, err := b.checkBotConnection(ctx, bot.ID)
		b.startBotRuntime(bot.ID)
		b.mu.Lock()
		b.ui.OpenDrawer = ""
		b.mu.Unlock()
		if err != nil {
			toast = sdui.ToastBi("已保存机器人，但连接校验失败："+err.Error(), "Saved bot; connection check failed: "+err.Error(), sdui.ToneWarning)
		} else {
			toast = sdui.ToastBi("已接入「"+bot.Name+"」："+res, "Connected "+bot.Name+": "+res, sdui.ToneSuccess)
		}

	case strings.HasPrefix(ev.ActionID, "set_ws:"):
		botID := strings.TrimPrefix(ev.ActionID, "set_ws:")
		dir := strVal("ws_pick_" + botID)
		if dir != "" {
			if bot, ok := b.getBot(botID); ok {
				bot.WorkspaceDir = filepath.Clean(dir)
				b.upsertBot(ctx, bot)
				toast = sdui.ToastBi("已更新工作区目录："+filepath.Base(bot.WorkspaceDir), "Workspace set to "+bot.WorkspaceDir, sdui.ToneSuccess)
			}
		}

	case strings.HasPrefix(ev.ActionID, "check_bot:"):
		botID := strings.TrimPrefix(ev.ActionID, "check_bot:")
		res, err := b.checkBotConnection(ctx, botID)
		if err != nil {
			toast = sdui.ToastBi("连接检查失败："+err.Error(), "Check failed: "+err.Error(), sdui.ToneDanger)
		} else {
			toast = sdui.ToastBi("连接正常："+res, "Healthy: "+res, sdui.ToneSuccess)
		}

	case strings.HasPrefix(ev.ActionID, "toggle_bot_run:"):
		botID := strings.TrimPrefix(ev.ActionID, "toggle_bot_run:")
		if bot, ok := b.getBot(botID); ok {
			bot.Enabled = !bot.Enabled
			b.upsertBot(ctx, bot)
			if bot.Enabled {
				b.startBotRuntime(bot.ID)
				toast = sdui.ToastBi("已启动机器人："+bot.Name, "Started "+bot.Name, sdui.ToneSuccess)
			} else {
				b.stopBotRuntime(bot.ID)
				toast = sdui.ToastBi("已暂停机器人："+bot.Name, "Paused "+bot.Name, sdui.ToneNeutral)
			}
		}

	case strings.HasPrefix(ev.ActionID, "toggle_bot_cfg:"):
		botID := strings.TrimPrefix(ev.ActionID, "toggle_bot_cfg:")
		b.mu.Lock()
		if b.ui.ExpandedBotID == botID {
			b.ui.ExpandedBotID = ""
		} else {
			b.ui.ExpandedBotID = botID
		}
		b.mu.Unlock()

	case strings.HasPrefix(ev.ActionID, "save_bot_cfg:"):
		botID := strings.TrimPrefix(ev.ActionID, "save_bot_cfg:")
		if bot, ok := b.getBot(botID); ok {
			p := "bcfg_" + botID + "_"
			if name := strVal(p + "name"); name != "" {
				bot.Name = name
			}
			if idx := intVal(p+"agent", -1); idx >= 0 && idx < len(agentOptions) {
				bot.Agent = agentOptions[idx]
			}
			if idx := intVal(p+"reply_format", -1); idx >= 0 && idx < len(replyFormatOptions) {
				bot.ReplyFormat = replyFormatOptions[idx]
			}
			if idx := intVal(p+"dm_mode", -1); idx >= 0 && idx < len(dmModeOptions) {
				bot.Access.DMMode = dmModeOptions[idx]
			}
			if idx := intVal(p+"group_mode", -1); idx >= 0 && idx < len(groupModeOptions) {
				bot.Access.GroupMode = groupModeOptions[idx]
			}
			bot.Access.DMAllowlist = splitCSV(strVal(p + "dm_allow"))
			bot.Access.GroupAllowlist = splitCSV(strVal(p + "grp_allow"))
			bot.Access.CommandAllowlist = splitCSV(strVal(p + "cmd_allow"))
			bot.ForwardApprovals = boolVal(p+"forward_approvals", bot.ForwardApprovals)
			b.upsertBot(ctx, bot)
			b.mu.Lock()
			b.ui.ExpandedBotID = ""
			b.mu.Unlock()
			toast = sdui.ToastBi("已保存机器人设置："+bot.Name, "Saved settings for "+bot.Name, sdui.ToneSuccess)
		}

	case strings.HasPrefix(ev.ActionID, "ask_remove:"):
		b.mu.Lock()
		b.ui.ConfirmRemoveID = strings.TrimPrefix(ev.ActionID, "ask_remove:")
		b.mu.Unlock()

	case ev.ActionID == "cancel_remove":
		b.mu.Lock()
		b.ui.ConfirmRemoveID = ""
		b.mu.Unlock()

	case strings.HasPrefix(ev.ActionID, "confirm_remove:"):
		botID := strings.TrimPrefix(ev.ActionID, "confirm_remove:")
		b.removeBot(ctx, botID)
		b.mu.Lock()
		b.ui.ConfirmRemoveID = ""
		if b.ui.ExpandedBotID == botID {
			b.ui.ExpandedBotID = ""
		}
		b.mu.Unlock()
		toast = sdui.ToastBi("已移除机器人接入", "Bot removed", sdui.ToneNeutral)

	case strings.HasPrefix(ev.ActionID, "unbind:"):
		tid := strings.TrimPrefix(ev.ActionID, "unbind:")
		b.unbindThread(tid)
		toast = sdui.ToastBi("已解绑会话路由："+tid, "Unbound route for "+tid, sdui.ToneNeutral)

	case ev.ActionID == "sweep_deferred":
		n := b.sweepDeferredRetries(ctx)
		toast = sdui.ToastBi(fmt.Sprintf("补发检查完成，已送达 %d 条", n), fmt.Sprintf("Sweep complete: %d delivered", n), sdui.ToneSuccess)

	case ev.ActionID == "save_global":
		b.mu.Lock()
		if idx := intVal("g_default_agent", -1); idx >= 0 && idx < len(agentOptions) {
			b.global.DefaultAgent = agentOptions[idx]
		}
		b.global.DefaultWorkspace = strVal("g_default_workspace")
		if maxB := intVal("g_max_bubble", b.global.MaxBubbleChars); maxB >= 200 {
			b.global.MaxBubbleChars = maxB
		}
		if days := intVal("g_hist_days", b.global.GroupHistoryDays); days >= 1 && days <= 90 {
			b.global.GroupHistoryDays = days
		}
		b.global.HideToolCallTags = boolVal("g_hide_tools", b.global.HideToolCallTags)
		b.global.GroupHistoryEnabled = boolVal("g_hist_on", b.global.GroupHistoryEnabled)
		b.global.ForwardApprovals = boolVal("g_forward_appr", b.global.ForwardApprovals)
		if srvURL := strVal("g_server_url"); srvURL != "" {
			b.global.MyCodeServerURL = strings.TrimRight(srvURL, "/")
		}
		b.global.MyCodeToken = strVal("g_server_token")
		b.syncLegacyCfgLocked()
		b.mu.Unlock()
		b.saveGlobal(ctx)
		toast = sdui.ToastBi("已保存全局设置", "Global settings saved", sdui.ToneSuccess)
	}

	resp := b.renderView(viewReq)
	resp.Toast = toast
	return resp
}

func splitCSV(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '，' || r == ';' || r == '\n'
	})
	var out []string
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// Guard unused time import if needed in future layout tweaks.
var _ = time.Now

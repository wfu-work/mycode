package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

// builtinCommands lists all primary slash commands supported across all 9 IM channels.
var builtinCommands = []struct {
	Name   string
	NameZH string
	DescZH string
	DescEN string
}{
	{"help", "帮助", "查看所有可用机器人指令", "Show all available bot commands"},
	{"status", "状态", "查看本机 MyCode 连通状态、工作区与会话", "Show host health, workspace, and bound session"},
	{"new", "新建", "开启并绑定全新会话（保留旧会话）", "Start and bind a new thread"},
	{"stop", "停止", "停止当前会话正在运行的任务", "Stop the active turn in this chat"},
	{"ws", "项目", "查看或切换当前机器人的工作区目录", "List or switch workspace directory"},
	{"agent", "智能体", "查看或切换默认智能体（claude/codex/antigravity/gemini）", "View or switch default agent provider"},
	{"sessions", "会话", "查看当前工作区下的活跃会话列表", "List sessions in current workspace"},
	{"session", "续接", "按序号或 ID 续接指定会话", "Bind chat to a session by index or ID"},
	{"history", "历史", "查看当前绑定会话最近 N 条消息（默认 3）", "Show latest N messages of bound session"},
	{"group", "群消息", "查看最近采集的群消息记录（用于按需总结）", "Inspect recent captured group messages"},
	{"repair", "诊断", "检查当前机器人权限与通道连接健康", "Check bot permissions and connection health"},
	{"clear", "解绑", "解除当前聊天与会话的绑定关系", "Unbind current chat session mapping"},
}

// canonicalCommandName maps both Chinese and English slash command names and
// common aliases onto a single canonical command identifier.
func canonicalCommandName(raw string) string {
	name := strings.TrimSpace(raw)
	name = strings.TrimPrefix(name, "/")
	name = strings.TrimPrefix(name, "／")
	name = strings.ToLower(strings.TrimSpace(name))
	switch name {
	case "help", "m", "menu", "帮助", "菜单", "说明":
		return "help"
	case "version", "版本":
		return "version"
	case "status", "状态":
		return "status"
	case "new", "新建", "新对话":
		return "new"
	case "clear", "解绑", "清空", "清除":
		return "clear"
	case "stop", "停止", "中止", "取消":
		return "stop"
	case "ws", "workspace", "workspaces", "wsl", "项目", "工作区", "目录":
		return "ws"
	case "agent", "model", "models", "智能体", "模型":
		return "agent"
	case "sessions", "sessionlist", "会话", "会话列表":
		return "sessions"
	case "session", "sess", "续接", "绑定", "bind":
		return "session"
	case "history", "历史", "记录":
		return "history"
	case "group", "grouphistory", "群消息", "群记录":
		return "group"
	case "repair", "诊断", "检查", "修复":
		return "repair"
	default:
		return name
	}
}

// parseSlashCommand reports whether trimmed text starts with `/` or full-width `／`
// (also handles Slack's leading-space workaround ` /status` and Chinese IME spacing).
func parseSlashCommand(raw string) (cmd string, arg string, ok bool) {
	trimmed := strings.TrimSpace(raw)
	var body string
	switch {
	case strings.HasPrefix(trimmed, "/"):
		body = strings.TrimPrefix(trimmed, "/")
	case strings.HasPrefix(trimmed, "／"):
		body = strings.TrimPrefix(trimmed, "／")
	default:
		return "", "", false
	}
	if body == "" {
		return "", "", false
	}
	if splitIdx := strings.IndexFunc(body, unicode.IsSpace); splitIdx >= 0 {
		cmd = strings.ToLower(strings.TrimSpace(body[:splitIdx]))
		arg = strings.TrimSpace(body[splitIdx:])
	} else {
		cmd = strings.ToLower(strings.TrimSpace(body))
	}
	// Strip Telegram @botname suffix from `/status@MyBot`.
	if at := strings.IndexByte(cmd, '@'); at > 0 {
		cmd = cmd[:at]
	}
	if cmd == "" {
		return "", "", false
	}
	return cmd, arg, true
}

func (b *imBridge) isCommandAllowed(bot *BotConfig, cmd string) bool {
	if bot == nil || len(bot.Access.CommandAllowlist) == 0 {
		return true
	}
	target := canonicalCommandName(cmd)
	for _, allowed := range bot.Access.CommandAllowlist {
		if canonicalCommandName(allowed) == target {
			return true
		}
	}
	return false
}

// handleSlashCommand executes built-in IM slash commands without sending them to the LLM.
// Returns (handled, replyText).
func (b *imBridge) handleSlashCommand(ctx context.Context, bot *BotConfig, msg InboundMessage, existing *ActiveRoute) (bool, string) {
	cmd, arg, ok := parseSlashCommand(msg.Text)
	if !ok {
		return false, ""
	}
	canon := canonicalCommandName(cmd)
	// Support `/会话 <序号或 ID>` as a natural shortcut for `/续接 <序号或 ID>`.
	if canon == "sessions" && arg != "" {
		canon = "session"
	}
	if !b.isCommandAllowed(bot, canon) {
		return true, fmt.Sprintf("当前机器人未开放命令 `/%s` 权限。", cmd)
	}

	switch canon {
	case "help":
		var sb strings.Builder
		sb.WriteString("MyCode 机器人可用指令：\n")
		for _, c := range builtinCommands {
			fmt.Fprintf(&sb, "/%s — %s\n", c.NameZH, c.DescZH)
		}
		sb.WriteString("同意 / 拒绝 — 快捷放行或拒绝待确认的工具调用\n")
		sb.WriteString("（同时兼容 /help、/status 等英文指令与全角 ／ 前缀）")
		return true, sb.String()

	case "version":
		return true, "MyCode IM 渠道插件 v2.0.3（9 渠道多机器人版）"

	case "status":
		botName := string(msg.Channel)
		ws := ""
		agentName := b.effectiveDefaultAgent(bot)
		transport := platformMetaByID(msg.Channel).TransportZH
		if bot != nil {
			botName = bot.Name
			ws = bot.WorkspaceDir
			if bot.Transport != "" {
				transport = bot.Transport
			}
		}
		if ws == "" {
			ws = "(轻量工作区 / 未指定目录)"
		}
		sessLine := "未绑定（发送任意消息将自动创建新会话）"
		if existing != nil && existing.ThreadID != "" {
			sessLine = existing.ThreadID
		}
		hostState := "已直连本机 MyCode 桌面端"
		if b.host == nil {
			hostState = "HTTP RPC 模式 (" + b.currentServerURL() + ")"
		}
		return true, fmt.Sprintf(
			"机器人：%s（%s）\n宿主状态：%s\n当前工作区：%s\n默认智能体：%s\n绑定会话：%s",
			botName, transport, hostState, ws, agentName, sessLine,
		)

	case "new":
		if existing != nil && existing.ThreadID != "" {
			b.unbindThread(existing.ThreadID)
		}
		if arg != "" {
			return true, fmt.Sprintf("已准备全新会话「%s」，请直接发送你的第一条消息。", arg)
		}
		return true, "已解绑旧会话映射（历史记录已完整保留），下一条消息将自动开启全新会话。"

	case "clear":
		if existing == nil || existing.ThreadID == "" {
			return true, "当前聊天尚未绑定会话。"
		}
		oldID := existing.ThreadID
		b.unbindThread(oldID)
		return true, fmt.Sprintf("已解除会话 %s 的绑定，历史对话在 MyCode 中保持不变。", oldID)

	case "stop":
		if existing == nil || existing.ThreadID == "" {
			return true, "当前聊天没有正在运行的绑定会话。"
		}
		b.stopTyping(existing.ThreadID)
		_ = b.callMyCodeRPC(ctx, "thread.stop", map[string]any{"thread_id": existing.ThreadID}, nil)
		return true, fmt.Sprintf("已向会话 %s 发送停止指令。", existing.ThreadID)

	case "ws":
		return true, b.handleWorkspaceCommand(ctx, bot, existing, arg)

	case "agent":
		return true, b.handleAgentCommand(ctx, bot, arg)

	case "sessions":
		return true, b.handleSessionsCommand(ctx, bot, existing)

	case "session":
		return true, b.handleBindSessionCommand(ctx, bot, msg, arg)

	case "history":
		n := 3
		if arg != "" {
			if parsed, err := strconv.Atoi(strings.TrimSpace(arg)); err == nil && parsed > 0 {
				n = min(parsed, 5)
			} else {
				return true, "用法：/历史 [1-5]（默认最近 3 条）"
			}
		}
		return true, b.handleHistoryCommand(ctx, existing, n)

	case "group":
		n := 10
		if arg != "" {
			if parsed, err := strconv.Atoi(strings.TrimSpace(arg)); err == nil && parsed > 0 {
				n = min(parsed, 30)
			}
		}
		recs := b.queryGroupHistory(msg.Channel, msg.ChatID, n)
		if len(recs) == 0 {
			return true, "当前会话暂无已采集的群消息记录。"
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "最近 %d 条已采集消息：\n", len(recs))
		for _, r := range recs {
			who := r.SenderName
			if who == "" {
				who = r.SenderID
			}
			fmt.Fprintf(&sb, "[%s] %s: %s\n", r.Timestamp.Local().Format("01-02 15:04"), who, truncateText(r.Text, 120))
		}
		return true, strings.TrimSpace(sb.String())

	case "repair":
		if bot == nil {
			return true, "请先在「设置 → IM 渠道」添加并启用机器人。"
		}
		res, err := b.checkBotConnection(ctx, bot.ID)
		if err != nil {
			return true, fmt.Sprintf("连接诊断未通过：%v\n请检查应用凭据、机器人开关及所需事件权限。", err)
		}
		return true, fmt.Sprintf("连接与权限检查正常：%s（%s）", res, time.Now().Format("15:04:05"))

	default:
		return false, ""
	}
}

func (b *imBridge) handleWorkspaceCommand(ctx context.Context, bot *BotConfig, existing *ActiveRoute, arg string) string {
	var workspaces []string
	if bot != nil && strings.TrimSpace(bot.WorkspaceDir) != "" {
		workspaces = append(workspaces, strings.TrimSpace(bot.WorkspaceDir))
	}
	if b.host != nil {
		if snap, err := b.host.WorkspaceInfo(ctx); err == nil && snap != nil {
			for _, repo := range snap.Repos {
				p := strings.TrimSpace(repo.Path)
				if p != "" && !containsString(workspaces, p) {
					workspaces = append(workspaces, p)
				}
			}
		}
	}

	if arg == "" {
		if len(workspaces) == 0 {
			return "当前未绑定工作区目录。可发送 `/项目 /绝对路径` 绑定，或在桌面端「设置 → IM 渠道」点击「选择目录」。"
		}
		var sb strings.Builder
		sb.WriteString("可用工作区列表（发送 `/项目 序号` 或 `/项目 /绝对路径` 切换）：\n")
		for i, w := range workspaces {
			mark := ""
			if bot != nil && filepath.Clean(w) == filepath.Clean(bot.WorkspaceDir) {
				mark = "（当前）"
			}
			fmt.Fprintf(&sb, "%d. %s%s\n", i+1, w, mark)
		}
		return strings.TrimSpace(sb.String())
	}

	target := strings.TrimSpace(arg)
	if idx, err := strconv.Atoi(target); err == nil && idx >= 1 && idx <= len(workspaces) {
		target = workspaces[idx-1]
	}
	if !filepath.IsAbs(target) {
		return "工作区必须是已存在的绝对目录路径，或 `/项目` 列表中的序号。"
	}
	if info, err := os.Stat(target); err != nil || !info.IsDir() {
		return fmt.Sprintf("目录不存在或无法访问：%s", target)
	}
	if bot != nil {
		updated := *bot
		updated.WorkspaceDir = filepath.Clean(target)
		b.upsertBot(ctx, updated)
	}
	if existing != nil && existing.ThreadID != "" {
		b.unbindThread(existing.ThreadID)
	}
	return fmt.Sprintf("已切换当前机器人工作区为：%s\n后续消息将在该目录下开启新会话。", filepath.Clean(target))
}

func (b *imBridge) handleAgentCommand(ctx context.Context, bot *BotConfig, arg string) string {
	providers := []string{"claude", "codex", "antigravity", "gemini", "opencode"}
	cur := b.effectiveDefaultAgent(bot)
	if arg == "" {
		var sb strings.Builder
		fmt.Fprintf(&sb, "当前默认智能体：%s\n可选智能体（发送 `/智能体 名称` 或序号切换）：\n", cur)
		for i, p := range providers {
			mark := ""
			if strings.EqualFold(p, cur) {
				mark = "（当前）"
			}
			fmt.Fprintf(&sb, "%d. %s%s\n", i+1, p, mark)
		}
		return strings.TrimSpace(sb.String())
	}
	choice := strings.ToLower(strings.TrimSpace(arg))
	if idx, err := strconv.Atoi(choice); err == nil && idx >= 1 && idx <= len(providers) {
		choice = providers[idx-1]
	}
	if bot != nil {
		updated := *bot
		updated.Agent = choice
		b.upsertBot(ctx, updated)
	} else {
		b.mu.Lock()
		b.global.DefaultAgent = choice
		b.cfg.DefaultAgent = choice
		b.mu.Unlock()
		b.saveGlobal(ctx)
	}
	return fmt.Sprintf("已将默认智能体切换为：%s（对新会话生效）。", choice)
}

func (b *imBridge) handleSessionsCommand(ctx context.Context, bot *BotConfig, existing *ActiveRoute) string {
	if b.host == nil {
		routes := b.listActiveRoutes()
		if len(routes) == 0 {
			return "暂无活跃会话。"
		}
		var sb strings.Builder
		sb.WriteString("已绑定路由会话：\n")
		for i, r := range routes {
			fmt.Fprintf(&sb, "%d. %s (%s)\n", i+1, r.ThreadID, r.Channel)
		}
		return strings.TrimSpace(sb.String())
	}
	snap, err := b.host.ListLiveSessions(ctx)
	if err != nil || snap == nil || len(snap.Sessions) == 0 {
		return "当前没有可续接的活跃会话。"
	}
	var sb strings.Builder
	sb.WriteString("当前活跃会话（发送 `/续接 序号` 或 `/续接 <ID>` 续接）：\n")
	for i, s := range snap.Sessions {
		if i >= 12 {
			fmt.Fprintf(&sb, "… 共 %d 个会话", len(snap.Sessions))
			break
		}
		title := strings.TrimSpace(s.Title)
		if title == "" {
			title = "未命名对话"
		}
		mark := ""
		if existing != nil && existing.ThreadID == s.ThreadID {
			mark = "（当前绑定）"
		}
		fmt.Fprintf(&sb, "%d. %s [%s] `%s`%s\n", i+1, title, s.Provider, s.ThreadID, mark)
	}
	return strings.TrimSpace(sb.String())
}

func (b *imBridge) handleBindSessionCommand(ctx context.Context, bot *BotConfig, msg InboundMessage, arg string) string {
	if strings.TrimSpace(arg) == "" {
		return "用法：/续接 <序号或会话 ID>"
	}
	targetID := strings.TrimSpace(arg)
	if idx, err := strconv.Atoi(targetID); err == nil && idx >= 1 && b.host != nil {
		if snap, err := b.host.ListLiveSessions(ctx); err == nil && snap != nil && idx <= len(snap.Sessions) {
			targetID = snap.Sessions[idx-1].ThreadID
		}
	}
	botID := ""
	if bot != nil {
		botID = bot.ID
	}
	b.bindRouteForBot(botID, msg.Channel, msg.ChatID, targetID)
	return fmt.Sprintf("已将当前聊天绑定到会话 `%s`，后续消息将直接续接该上下文。", targetID)
}

func (b *imBridge) handleHistoryCommand(ctx context.Context, existing *ActiveRoute, limit int) string {
	if existing == nil || existing.ThreadID == "" {
		return "当前聊天尚未绑定会话，无法读取历史。"
	}
	if b.host == nil {
		return fmt.Sprintf("当前已绑定会话 `%s`（需在桌面端启用 session.read 读取详细消息）。", existing.ThreadID)
	}
	snap, err := b.host.SessionInfo(ctx, existing.ThreadID)
	if err != nil || snap == nil {
		return fmt.Sprintf("无法读取会话 `%s` 的历史记录。", existing.ThreadID)
	}
	return fmt.Sprintf(
		"会话：%s（%s · 状态：%s）\n工作目录：%s\n总计 %d 步对话，上下文 %d / %d tokens（最近 %d 条详情请于桌面端查看）。",
		snap.Title, snap.Provider, snap.Status, snap.WorktreePath, len(snap.Steps), snap.ContextUsed, snap.ContextWindow, limit,
	)
}

// parseApprovalReply parses Chinese or English inline tool-approval responses.
func parseApprovalReply(raw string) (decision string, ok bool) {
	norm := strings.ToLower(strings.TrimSpace(raw))
	norm = strings.TrimPrefix(norm, "/")
	norm = strings.TrimPrefix(norm, "／")
	norm = strings.TrimSpace(norm)
	switch norm {
	case "同意", "允许", "放行", "批准", "通过", "approve", "allow", "y", "yes":
		return "approved", true
	case "拒绝", "不允许", "否决", "取消", "deny", "reject", "n", "no":
		return "denied", true
	default:
		return "", false
	}
}

// buildNativeTelegramCommands returns Telegram setMyCommands payload for private/group menus.
func buildNativeTelegramCommands(isGroup bool) []map[string]string {
	out := make([]map[string]string, 0, len(builtinCommands))
	for _, c := range builtinCommands {
		if isGroup && (c.Name == "history" || c.Name == "repair") {
			continue
		}
		out = append(out, map[string]string{
			"command":     c.Name,
			"description": c.DescZH,
		})
	}
	return out
}

func containsString(list []string, target string) bool {
	for _, item := range list {
		if item == target {
			return true
		}
	}
	return false
}

func truncateText(s string, maxRunes int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= maxRunes {
		return string(r)
	}
	return string(r[:maxRunes]) + "…"
}

// hostAPI abstracts sidecar.HostClient methods used by imBridge for testability.
type hostAPI interface {
	kvBackend
	WorkspaceInfo(ctx context.Context) (*sidecar.WorkspaceSnapshot, error)
	SessionInfo(ctx context.Context, threadID string) (*sidecar.SessionSnapshot, error)
	ListLiveSessions(ctx context.Context) (*sidecar.LiveSessionsSnapshot, error)
	TaskDispatch(ctx context.Context, req sidecar.TaskDispatchRequest) (*sidecar.TaskDispatchResult, error)
	ReadWorkspaceFile(ctx context.Context, root, relPath string, maxBytes int64) ([]byte, error)
	Notify(ctx context.Context, title, body string, tone interface{ String() string }) error
}

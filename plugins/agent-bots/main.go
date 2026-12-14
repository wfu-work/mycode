package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

func buildServer(in io.Reader, out io.Writer, mgr *botManager) *sidecar.Server {
	srv := sidecar.NewServer(in, out)
	srv.OnInit(func(_ context.Context, init sidecar.InitParams) error {
		mgr.applyConfig(init.Config)
		return nil
	})

	srv.Handle("bots.list", func(_ context.Context, _ json.RawMessage) (any, error) {
		return map[string]any{"bots": mgr.ListBots(), "rooms": mgr.ListRooms()}, nil
	})

	srv.Handle("bots.create", func(_ context.Context, params json.RawMessage) (any, error) {
		var in BotPersona
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, &sidecar.RPCError{Code: sidecar.CodeInvalidParams, Message: err.Error()}
		}
		return mgr.CreateBot(in)
	})

	srv.Handle("bots.turn", func(_ context.Context, params json.RawMessage) (any, error) {
		var p struct {
			BotID          string `json:"bot_id"`
			UserPrompt     string `json:"user_prompt"`
			AssistantReply string `json:"assistant_reply"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &sidecar.RPCError{Code: sidecar.CodeInvalidParams, Message: err.Error()}
		}
		rotated, seq, err := mgr.RecordBotTurn(p.BotID, p.UserPrompt, p.AssistantReply)
		if err != nil {
			return nil, err
		}
		return map[string]any{"rotated": rotated, "topic_seq": seq}, nil
	})

	srv.Handle("bots.search_history", func(_ context.Context, params json.RawMessage) (any, error) {
		var p struct {
			BotID string `json:"bot_id"`
			Query string `json:"query"`
		}
		_ = json.Unmarshal(params, &p)
		return map[string]any{"archives": mgr.SearchArchivedTranscripts(p.BotID, p.Query)}, nil
	})

	srv.Handle("rooms.create", func(_ context.Context, params json.RawMessage) (any, error) {
		var p struct {
			Name      string   `json:"name"`
			MemberIDs []string `json:"member_ids"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &sidecar.RPCError{Code: sidecar.CodeInvalidParams, Message: err.Error()}
		}
		return mgr.CreateRoom(p.Name, p.MemberIDs)
	})

	srv.Handle("rooms.post", func(ctx context.Context, params json.RawMessage) (any, error) {
		var p struct {
			RoomID string `json:"room_id"`
			Text   string `json:"text"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &sidecar.RPCError{Code: sidecar.CodeInvalidParams, Message: err.Error()}
		}
		msgs, err := mgr.PostRoomMessage(ctx, p.RoomID, p.Text)
		if err != nil {
			return nil, err
		}
		return map[string]any{"messages": msgs}, nil
	})

	srv.HandleMentions(
		func(_ context.Context, req sidecar.MentionSearchRequest) ([]sidecar.MentionItem, error) {
			q := strings.ToLower(strings.TrimSpace(req.Query))
			bots := mgr.ListBots()
			var items []sidecar.MentionItem
			for _, b := range bots {
				if q != "" && !strings.Contains(strings.ToLower(b.Handle), q) && !strings.Contains(strings.ToLower(b.Name), q) {
					continue
				}
				items = append(items, sidecar.MentionItem{
					ID:              b.ID,
					PluginID:        "mycode-agent-bots",
					Prefix:          "bot",
					Token:           "@bot:" + b.Handle,
					Label:           b.Name,
					Subtitle:        fmt.Sprintf("%s · %s", b.Provider, b.Model),
					Badge:           b.Avatar,
					ContextMarkdown: formatBotContextMarkdown(b),
				})
			}
			return items, nil
		},
		func(_ context.Context, req sidecar.MentionResolveRequest) (*sidecar.MentionResolveResponse, error) {
			key := req.ID
			if key == "" {
				key = strings.TrimPrefix(req.Token, "@bot:")
			}
			b, ok := mgr.FindByHandleOrID(key)
			if !ok {
				return nil, fmt.Errorf("bot %q not found", key)
			}
			md := formatBotContextMarkdown(b)
			return &sidecar.MentionResolveResponse{
				Item: sidecar.MentionItem{
					ID:              b.ID,
					PluginID:        "mycode-agent-bots",
					Prefix:          "bot",
					Token:           "@bot:" + b.Handle,
					Label:           b.Name,
					ContextMarkdown: md,
				},
				ContextMarkdown: md,
			}, nil
		},
	)

	srv.HandleComposerCommand(func(_ context.Context, req sidecar.ComposerCommandInvokeRequest) (*sidecar.ComposerCommandInvokeResponse, error) {
		switch req.Name {
		case "bot":
			parts := strings.Fields(strings.TrimSpace(req.Args))
			if len(parts) >= 2 {
				if b, ok := mgr.FindByHandleOrID(parts[0]); ok {
					prompt := fmt.Sprintf("%s\n\nUser request: %s", formatBotContextMarkdown(b), strings.Join(parts[1:], " "))
					return &sidecar.ComposerCommandInvokeResponse{
						Handled: true,
						Prompt:  prompt,
						Toast:   sdui.ToastBi("已应用人设 @"+b.Handle, "Applied persona @"+b.Handle, sdui.ToneAccent),
					}, nil
				}
			}
			return &sidecar.ComposerCommandInvokeResponse{
				Handled:       true,
				OpenPluginTab: &sdui.PluginTabTarget{PluginID: "mycode-agent-bots", Route: "bots"},
			}, nil
		case "room":
			return &sidecar.ComposerCommandInvokeResponse{
				Handled:       true,
				OpenPluginTab: &sdui.PluginTabTarget{PluginID: "mycode-agent-bots", Route: "bots"},
			}, nil
		default:
			return &sidecar.ComposerCommandInvokeResponse{Handled: false}, nil
		}
	})

	srv.HandleUI(
		func(_ context.Context, req sdui.ViewRequest) (*sdui.UIResponse, error) {
			return renderBotsView(req, mgr), nil
		},
		func(_ context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
			if ev.ActionID == "create_bot" {
				name, _ := ev.FormValues["name"].(string)
				handle, _ := ev.FormValues["handle"].(string)
				provider, _ := ev.FormValues["provider"].(string)
				prompt, _ := ev.FormValues["system_prompt"].(string)
				created, err := mgr.CreateBot(BotPersona{Name: name, Handle: handle, Provider: provider, SystemPrompt: prompt})
				resp := renderBotsView(sdui.ViewRequest{Kind: "page", Route: "bots"}, mgr)
				if err != nil {
					resp.Toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
				} else {
					resp.Toast = sdui.ToastBi("已创建机器人 @"+created.Handle, "Created bot @"+created.Handle, sdui.ToneSuccess)
				}
				return resp, nil
			}
			return renderBotsView(sdui.ViewRequest{Kind: "page", Route: "bots"}, mgr), nil
		},
	)
	return srv
}

func formatBotContextMarkdown(b BotPersona) string {
	return fmt.Sprintf("### Persona: %s (`@%s`)\n- Provider: `%s` · Model: `%s`\n- System Instructions: %s",
		b.Name, b.Handle, b.Provider, b.Model, b.SystemPrompt)
}

func renderBotsView(req sdui.ViewRequest, mgr *botManager) *sdui.UIResponse {
	bots := mgr.ListBots()
	rooms := mgr.ListRooms()

	if req.Kind == "inspector" {
		kv := make([]sdui.UINode, 0, len(bots))
		for i, b := range bots {
			kv = append(kv, sdui.KeyValueL(
				"bot-kv-"+b.ID,
				"@"+b.Handle,
				sdui.Bi(fmt.Sprintf("%s · 话题 #%d", b.Provider, b.TopicSeq), fmt.Sprintf("%s · Topic #%d", b.Provider, b.TopicSeq)),
				true,
				sdui.ToneAccent,
				i < len(bots)-1,
			))
		}
		root := sdui.Column("bots-insp-root", 12,
			sdui.KpiL("bots-insp-kpi", sdui.Bi("人设机器人", "Persona Bots"), fmt.Sprintf("%d", len(bots)), sdui.Bi("在输入框键入 @bot: 即可召唤", "Type @bot: in composer"), sdui.ToneAccent),
			sdui.CardL("bots-insp-list", sdui.Bi("可用人设列表", "Available Personas"), sdui.Bi("1 对 1 自动话题轮换 + 多人协作房间", "1-on-1 auto topic rotation + group rooms"), fmt.Sprintf("%d", len(bots)), sdui.ToneNeutral, kv...),
		)
		return &sdui.UIResponse{Root: &root}
	}

	botRows := make([][]any, 0, len(bots))
	for _, b := range bots {
		botRows = append(botRows, []any{
			map[string]any{"text": "@" + b.Handle, "badge": true, "tone": string(sdui.ToneAccent)},
			map[string]any{"text": b.Name, "weight": "medium"},
			map[string]any{"text": b.Provider, "mono": true},
			map[string]any{"text": sdui.Bi(fmt.Sprintf("#%d（%d 轮）", b.TopicSeq, b.TurnCount), fmt.Sprintf("#%d (%d turns)", b.TopicSeq, b.TurnCount)), "mono": true},
			map[string]any{"text": sdui.Bi(fmt.Sprintf("%d 个归档", len(b.ArchivedTopics)), fmt.Sprintf("%d archived", len(b.ArchivedTopics))), "muted": true},
		})
	}
	roomRows := make([][]any, 0, len(rooms))
	for _, r := range rooms {
		roomRows = append(roomRows, []any{
			map[string]any{"text": r.Name, "weight": "medium"},
			map[string]any{"text": sdui.Bi(fmt.Sprintf("%d 个成员", len(r.MemberIDs)), fmt.Sprintf("%d bots", len(r.MemberIDs))), "badge": true, "tone": string(sdui.ToneSuccess)},
			map[string]any{"text": sdui.Bi(fmt.Sprintf("%d 条消息", len(r.Messages)), fmt.Sprintf("%d msgs", len(r.Messages))), "mono": true},
			map[string]any{"text": fmt.Sprintf("%d PASS", r.PassCount), "mono": true, "muted": true},
		})
	}

	root := sdui.Column("bots-page-root", 16,
		sdui.PageHeader(
			"bots-hdr",
			sdui.Bi("Agent 人设与多机器人协作", "Agent Personas & Multi-Bot Collaboration"),
			sdui.Bi("为不同研发角色定制独立系统提示词与偏好 Agent，支持 @bot: 召唤与多方群聊协同", "Define specialized personas with dedicated system prompts and collaborate in multi-bot rooms"),
		),
		sdui.Grid("bots-kpis", 3, 12,
			sdui.KpiL("bots-kpi-count", sdui.Bi("人设机器人", "Persona Bots"), fmt.Sprintf("%d", len(bots)), sdui.Bi("输入框键入 @bot: 随时调用", "Available via @bot mentions"), sdui.ToneAccent),
			sdui.KpiL("bots-kpi-rooms", sdui.Bi("多人协作房间", "Group Rooms"), fmt.Sprintf("%d", len(rooms)), sdui.Bi("2–6 成员 · 支持静默 PASS", "2-6 members · PASS token"), sdui.ToneSuccess),
			sdui.KpiL("bots-kpi-hops", sdui.Bi("防死循环护栏", "Loop Guard"), sdui.Bi(fmt.Sprintf("最多 %d 跳", DefaultMaxBotHops), fmt.Sprintf("%d hops", DefaultMaxBotHops)), sdui.Bi("超过 24 小时或 30 轮自动归档", "Auto-rotate after 24h / 30 turns"), sdui.ToneNeutral),
		),
		sdui.CardL(
			"bots-create-card",
			sdui.Bi("创建自定义人设机器人", "Create Custom Persona Bot"),
			sdui.Bi("为机器人指定名称、@ 句柄及专属角色指令", "Assign independent system prompt and preferred coding agent"),
			nil,
			"",
			sdui.Grid("bots-form-row", 2, 12,
				sdui.InputL("bots-in-name", "name", sdui.Bi("显示名称", "Display Name"), sdui.Bi("例如：数据库性能调优专家", "Database Tuning Expert"), ""),
				sdui.InputL("bots-in-handle", "handle", sdui.Bi("引用句柄 (Handle)", "Handle"), sdui.Bi("例如：dba", "dba"), ""),
			),
			sdui.InputL("bots-in-prompt", "system_prompt", sdui.Bi("系统人设指令", "System Instructions"), sdui.Bi("例如：专注分析 SQLite/Postgres 索引、执行计划与锁竞争问题", "Analyze SQLite/Postgres indexes, query plans, and lock contention."), ""),
			sdui.Row("bots-form-actions", 8, "end", "center",
				sdui.ButtonL("bots-create-btn", sdui.Bi("创建机器人", "Create Bot"), "primary", "create_bot"),
			),
		),
		sdui.CardL(
			"bots-dir-card",
			sdui.Bi("人设目录", "Persona Directory"),
			sdui.Bi("长对话会自动轮换为新话题，历史话题保留归档检索", "Long 1-on-1 sessions auto-rotate into fresh topics with archived search"),
			fmt.Sprintf("%d", len(bots)),
			sdui.ToneAccent,
			sdui.DataTableL(
				"bots-dir-table",
				[]any{
					sdui.Bi("句柄", "Handle"),
					sdui.Bi("名称", "Name"),
					sdui.Bi("底层 Agent", "Agent"),
					sdui.Bi("当前话题", "Active Topic"),
					sdui.Bi("历史归档", "Archive"),
				},
				botRows,
				map[string]any{
					"column_weights": []float64{1.0, 1.4, 0.9, 1.1, 0.9},
					"column_aligns":  []string{"left", "left", "left", "right", "right"},
					"empty_title":    sdui.Bi("暂无人设机器人", "No persona bots yet"),
					"empty_subtitle": sdui.Bi("使用上方表单创建您的第一个专职 Agent 人设", "Create your first persona bot using the form above"),
				},
			),
		),
		sdui.CardL(
			"bots-rooms-card",
			sdui.Bi("多机器人协作房间", "Multi-Bot Group Rooms"),
			sdui.Bi("支持 @ 精准路由、MAX_BOT_HOPS 防循环护栏与 PASS 静默跳过", "@mention routing with MAX_BOT_HOPS anti-loop & PASS suppression"),
			fmt.Sprintf("%d", len(rooms)),
			sdui.ToneNeutral,
			sdui.DataTableL(
				"bots-rooms-table",
				[]any{
					sdui.Bi("房间名称", "Room"),
					sdui.Bi("参与成员", "Members"),
					sdui.Bi("协作记录", "Transcript"),
					sdui.Bi("静默跳过", "Silent PASS"),
				},
				roomRows,
				map[string]any{
					"column_weights": []float64{1.5, 1.0, 1.0, 0.9},
					"column_aligns":  []string{"left", "center", "right", "right"},
					"empty_title":    sdui.Bi("暂无多人协作房间", "No group rooms yet"),
					"empty_subtitle": sdui.Bi("每个房间可容纳 2–6 个机器人按 @mention 接力协作（上限 4 跳防死循环）", "Create a room with 2–6 bots using @mention routing (MAX_BOT_HOPS=4)"),
				},
			),
		),
	)
	return &sdui.UIResponse{Root: &root}
}

func main() {
	srv := buildServer(os.Stdin, os.Stdout, newBotManager())
	_ = srv.Serve(context.Background())
}

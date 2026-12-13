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
						Toast:   &sdui.ToastMessage{Text: "Applied persona @" + b.Handle, Tone: sdui.ToneAccent},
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
					resp.Toast = &sdui.ToastMessage{Text: "Created bot @" + created.Handle, Tone: sdui.ToneSuccess}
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
		for _, b := range bots {
			kv = append(kv, sdui.KeyValueRow("bot-kv-"+b.ID, "@"+b.Handle, fmt.Sprintf("%s · Topic #%d", b.Provider, b.TopicSeq), true, sdui.ToneAccent))
		}
		root := sdui.Column("bots-insp-root", 10,
			sdui.KpiMetric("bots-insp-kpi", "Persona Bots", fmt.Sprintf("%d", len(bots)), "Type @bot: in composer", sdui.ToneAccent),
			sdui.Card("bots-insp-list", "Available Personas", "1-on-1 auto topic rotation + group rooms", kv...),
		)
		return &sdui.UIResponse{Root: &root}
	}

	botRows := make([][]string, 0, len(bots))
	for _, b := range bots {
		botRows = append(botRows, []string{"@" + b.Handle, b.Name, b.Provider, fmt.Sprintf("#%d (%d turns)", b.TopicSeq, b.TurnCount), fmt.Sprintf("%d archived", len(b.ArchivedTopics))})
	}
	roomRows := make([][]string, 0, len(rooms))
	for _, r := range rooms {
		roomRows = append(roomRows, []string{r.Name, fmt.Sprintf("%d bots", len(r.MemberIDs)), fmt.Sprintf("%d msgs", len(r.Messages)), fmt.Sprintf("%d PASS", r.PassCount)})
	}
	if len(roomRows) == 0 {
		roomRows = append(roomRows, []string{"No group rooms yet", "2-6 bots per room", "@mention routing", "MAX_BOT_HOPS=4"})
	}

	root := sdui.Column("bots-page-root", 14,
		sdui.Text("bots-title", "Agent Personas & Multi-Bot Collaboration", 15, false),
		sdui.Grid("bots-kpis", 3, 10,
			sdui.KpiMetric("bots-kpi-count", "Persona Bots", fmt.Sprintf("%d", len(bots)), "Available via @bot mentions", sdui.ToneAccent),
			sdui.KpiMetric("bots-kpi-rooms", "Group Rooms", fmt.Sprintf("%d", len(rooms)), "2-6 members · PASS token", sdui.ToneSuccess),
			sdui.KpiMetric("bots-kpi-hops", "Loop Guard", fmt.Sprintf("%d hops", DefaultMaxBotHops), "Auto-rotate after 24h / 30 turns", sdui.ToneNeutral),
		),
		sdui.Card("bots-create-card", "Create Custom Persona Bot", "Assign independent system prompt and preferred coding agent",
			sdui.Input("bots-in-name", "name", "Display Name", "Database Tuning Expert", ""),
			sdui.Input("bots-in-handle", "handle", "Handle", "dba", ""),
			sdui.Input("bots-in-prompt", "system_prompt", "System Instructions", "Analyze SQLite/Postgres indexes, query plans, and lock contention.", ""),
			sdui.Button("bots-create-btn", "Create Bot", "primary", "create_bot"),
		),
		sdui.Card("bots-dir-card", "Persona Directory", "Long 1-on-1 sessions auto-rotate into fresh topics with archived search",
			sdui.DataTable("bots-dir-table", []string{"Handle", "Name", "Agent", "Active Topic", "Archive"}, botRows),
		),
		sdui.Card("bots-rooms-card", "Multi-Bot Group Rooms", "@mention routing with MAX_BOT_HOPS anti-loop & PASS suppression",
			sdui.DataTable("bots-rooms-table", []string{"Room", "Members", "Transcript", "Silent PASS"}, roomRows),
		),
	)
	return &sdui.UIResponse{Root: &root}
}

func main() {
	srv := buildServer(os.Stdin, os.Stdout, newBotManager())
	_ = srv.Serve(context.Background())
}

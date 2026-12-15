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
	srv.OnInit(func(ctx context.Context, init sidecar.InitParams) error {
		mgr.SetHost(srv.Host())
		mgr.SetOnChange(func() {
			if pageResp := renderBotsView(context.Background(), sdui.ViewRequest{Kind: "page", Route: "bots"}, mgr); pageResp != nil && pageResp.Root != nil {
				_ = srv.NotifyUIDelta(sdui.NodeDelta{
					TargetNodeID: "bots-page-root",
					Op:           "replace",
					Node:         pageResp.Root,
				})
			}
			if setResp := renderBotsView(context.Background(), sdui.ViewRequest{Kind: "settings", Route: "bots"}, mgr); setResp != nil && setResp.Root != nil {
				_ = srv.NotifyUIDelta(sdui.NodeDelta{
					TargetNodeID: "bots-settings-root",
					Op:           "replace",
					Node:         setResp.Root,
				})
			}
			if sbResp := renderSidebarItemsView(mgr); sbResp != nil && sbResp.Root != nil {
				_ = srv.NotifyUIDelta(sdui.NodeDelta{
					TargetNodeID: "bots-sidebar-items-root",
					Op:           "replace",
					Node:         sbResp.Root,
				})
			}
		})
		_ = mgr.LoadState(ctx)
		mgr.applyConfig(init.Config)
		mgr.SeedStarterRoomIfEmpty(ctx)
		return nil
	})

	srv.HandleHook(func(_ context.Context, req sidecar.HookRequest) (*sidecar.HookDecision, error) {
		if req.Stage == "on_turn_completed" {
			reply := ""
			personaEntityID := ""
			if req.Meta != nil {
				if r, ok := req.Meta["reply"].(string); ok {
					reply = r
				}
				if pid, ok := req.Meta["persona_entity_id"].(string); ok {
					personaEntityID = pid
				}
			}
			if reply == "" {
				reply = req.ToolOutput
			}
			mgr.HandleTurnCompletedWithPersona(req.ThreadID, personaEntityID, req.Prompt, reply, req.Outcome)
		}
		return &sidecar.HookDecision{Allow: true}, nil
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

	srv.Handle("bots.update", func(_ context.Context, params json.RawMessage) (any, error) {
		var in BotPersona
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, &sidecar.RPCError{Code: sidecar.CodeInvalidParams, Message: err.Error()}
		}
		return mgr.UpdateBot(in.ID, in)
	})

	srv.Handle("bots.delete", func(_ context.Context, params json.RawMessage) (any, error) {
		var p struct {
			BotID string `json:"bot_id"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &sidecar.RPCError{Code: sidecar.CodeInvalidParams, Message: err.Error()}
		}
		return map[string]any{"deleted": mgr.DeleteBot(p.BotID)}, nil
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
			Name        string   `json:"name"`
			Description string   `json:"description"`
			Mode        RoomMode `json:"mode"`
			WorkDir     string   `json:"work_dir"`
			MemberIDs   []string `json:"member_ids"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &sidecar.RPCError{Code: sidecar.CodeInvalidParams, Message: err.Error()}
		}
		if p.Mode != "" || p.Description != "" || p.WorkDir != "" {
			return mgr.CreateRoomWithOptions(p.Name, p.Description, p.Mode, p.WorkDir, p.MemberIDs)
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
				if q != "" && !strings.Contains(strings.ToLower(b.Handle), q) &&
					!strings.Contains(strings.ToLower(b.Name), q) &&
					!strings.Contains(strings.ToLower(b.Tag), q) {
					continue
				}
				sub := b.Provider
				if b.Model != "" {
					sub += " · " + b.Model
				}
				items = append(items, sidecar.MentionItem{
					ID:              b.ID,
					PluginID:        "mycode-agent-bots",
					Prefix:          "bot",
					Token:           "@bot:" + b.Handle,
					Label:           b.Name,
					Subtitle:        sub,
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
			mgr.mu.Lock()
			mgr.ui.ActiveTab = 1
			mgr.mu.Unlock()
			return &sidecar.ComposerCommandInvokeResponse{
				Handled:       true,
				OpenPluginTab: &sdui.PluginTabTarget{PluginID: "mycode-agent-bots", Route: "bots"},
			}, nil
		case "room":
			mgr.mu.Lock()
			mgr.ui.ActiveTab = 0
			mgr.mu.Unlock()
			return &sidecar.ComposerCommandInvokeResponse{
				Handled:       true,
				OpenPluginTab: &sdui.PluginTabTarget{PluginID: "mycode-agent-bots", Route: "bots"},
			}, nil
		default:
			return &sidecar.ComposerCommandInvokeResponse{Handled: false}, nil
		}
	})

	srv.HandleUI(
		func(ctx context.Context, req sdui.ViewRequest) (*sdui.UIResponse, error) {
			return renderBotsView(ctx, req, mgr), nil
		},
		func(ctx context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
			return handleUIEvent(ctx, ev, mgr), nil
		},
	)
	return srv
}

func formatBotContextMarkdown(b BotPersona) string {
	return fmt.Sprintf("### Persona: %s (`@%s`)\n- Provider: `%s` · Model: `%s`\n- System Instructions: %s",
		b.Name, b.Handle, b.Provider, b.Model, b.SystemPrompt)
}

func main() {
	srv := buildServer(os.Stdin, os.Stdout, newBotManager())
	_ = srv.Serve(context.Background())
}

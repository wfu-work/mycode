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

func buildServer(in io.Reader, out io.Writer, br *imBridge) *sidecar.Server {
	srv := sidecar.NewServer(in, out)
	srv.OnInit(func(_ context.Context, init sidecar.InitParams) error {
		br.applyConfig(init.Config)
		return nil
	})
	srv.OnShutdown(func() {
		for _, r := range br.listActiveRoutes() {
			br.stopTyping(r.ThreadID)
		}
	})

	srv.Handle("im.route_inbound", func(ctx context.Context, params json.RawMessage) (any, error) {
		var msg InboundMessage
		if err := json.Unmarshal(params, &msg); err != nil {
			return nil, &sidecar.RPCError{Code: sidecar.CodeInvalidParams, Message: err.Error()}
		}
		return br.HandleInbound(ctx, msg)
	})

	srv.Handle("im.active_routes", func(_ context.Context, _ json.RawMessage) (any, error) {
		return map[string]any{"routes": br.listActiveRoutes()}, nil
	})

	srv.Handle("im.unbind_route", func(_ context.Context, params json.RawMessage) (any, error) {
		var p struct {
			ThreadID string `json:"thread_id"`
		}
		if err := json.Unmarshal(params, &p); err != nil || strings.TrimSpace(p.ThreadID) == "" {
			return nil, &sidecar.RPCError{Code: sidecar.CodeInvalidParams, Message: "thread_id is required"}
		}
		return map[string]any{"removed": br.unbindThread(p.ThreadID)}, nil
	})

	srv.HandleHook(func(ctx context.Context, req sidecar.HookRequest) (*sidecar.HookDecision, error) {
		switch req.Stage {
		case "on_turn_completed":
			reply := ""
			var attachments []string
			if req.Meta != nil {
				if r, ok := req.Meta["reply"].(string); ok {
					reply = r
				}
				if rawAtts, ok := req.Meta["attachments"].([]any); ok {
					for _, it := range rawAtts {
						if s, ok := it.(string); ok && strings.TrimSpace(s) != "" {
							attachments = append(attachments, strings.TrimSpace(s))
						}
					}
				}
			}
			if reply == "" {
				reply = req.ToolOutput
			}
			if reply == "" {
				reply = fmt.Sprintf("Task completed (%s)", req.Outcome)
			}
			_, _ = br.HandleTurnCompleted(ctx, req.ThreadID, reply, attachments)
		case "pre_tool_use":
			approvalID := ""
			if req.Meta != nil {
				if id, ok := req.Meta["approval_id"].(string); ok {
					approvalID = id
				}
			}
			if approvalID != "" {
				_, _ = br.HandleApprovalPrompt(ctx, req.ThreadID, approvalID, req.ToolName, req.ToolCommand)
			}
		}
		return &sidecar.HookDecision{Allow: true}, nil
	})

	srv.HandleUI(
		func(_ context.Context, req sdui.ViewRequest) (*sdui.UIResponse, error) {
			return br.renderView(req), nil
		},
		func(_ context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
			if strings.HasPrefix(ev.ActionID, "unbind:") {
				tid := strings.TrimPrefix(ev.ActionID, "unbind:")
				br.unbindThread(tid)
				resp := br.renderView(sdui.ViewRequest{Kind: "page", Route: "im-channels"})
				resp.Toast = &sdui.ToastMessage{Text: "Unbound route for " + tid, Tone: sdui.ToneNeutral}
				return resp, nil
			}
			return br.renderView(sdui.ViewRequest{Kind: "page", Route: "im-channels"}), nil
		},
	)
	return srv
}

func (b *imBridge) renderView(req sdui.ViewRequest) *sdui.UIResponse {
	b.mu.RLock()
	cfg := b.cfg
	st := b.stats
	b.mu.RUnlock()
	routes := b.listActiveRoutes()

	configuredCount := 0
	if cfg.TelegramToken != "" {
		configuredCount++
	}
	if cfg.FeishuEndpoint != "" {
		configuredCount++
	}
	if cfg.WeChatBridgeURL != "" {
		configuredCount++
	}

	if req.Kind == "slot" || req.SlotID == sdui.SlotSidebarFooterWidgets {
		tone := sdui.ToneNeutral
		if configuredCount > 0 {
			tone = sdui.ToneSuccess
		}
		pill := sdui.StatusPill("im-footer-pill", fmt.Sprintf("IM %dch · %d routes", configuredCount, len(routes)), tone)
		return &sdui.UIResponse{Root: &pill}
	}

	rows := make([][]string, 0, len(routes))
	for _, r := range routes {
		rows = append(rows, []string{string(r.Channel), r.ChatID, r.ThreadID, r.LastActivity.Format("15:04:05")})
	}
	if len(rows) == 0 {
		rows = append(rows, []string{"-", "No active IM-originated sessions (desktop turns stay isolated)", "-", "-"})
	}

	chStatus := func(ok bool) (string, sdui.Tone) {
		if ok {
			return "Configured", sdui.ToneSuccess
		}
		return "Not set", sdui.ToneNeutral
	}
	tgText, tgTone := chStatus(cfg.TelegramToken != "")
	fsText, fsTone := chStatus(cfg.FeishuEndpoint != "")
	wxText, wxTone := chStatus(cfg.WeChatBridgeURL != "")

	root := sdui.Column("im-channels-root", 14,
		sdui.Text("im-title", "Bidirectional IM Channels Bridge", 15, false),
		sdui.Grid("im-kpis", 3, 10,
			sdui.KpiMetric("im-kpi-ch", "Configured Channels", fmt.Sprintf("%d / 3", configuredCount), "Telegram · Feishu · WeChat", sdui.ToneAccent),
			sdui.KpiMetric("im-kpi-routes", "ACTIVE_ROUTES", fmt.Sprintf("%d", len(routes)), fmt.Sprintf("%d desktop turns isolated", st.SkippedLocal), sdui.ToneSuccess),
			sdui.KpiMetric("im-kpi-msgs", "Bridged Messages", fmt.Sprintf("%d in / %d out", st.InboundCount, st.OutboundCount), st.LastEvent, sdui.ToneNeutral),
		),
		sdui.Card("im-platforms-card", "Channel Readiness", "Secrets encrypted via MyCode AES-256-GCM vault",
			sdui.KeyValueRow("im-kv-tg", "Telegram Bot API", tgText, true, tgTone),
			sdui.KeyValueRow("im-kv-fs", "Feishu / Lark", fsText, true, fsTone),
			sdui.KeyValueRow("im-kv-wx", "WeChat SSE Bridge", wxText, true, wxTone),
		),
		sdui.Card("im-routes-card", "Active IM Route Bindings", "Only IM-initiated threads stream replies back externally",
			sdui.DataTable("im-routes-table", []string{"Channel", "Chat ID", "Thread ID", "Last Activity"}, rows),
		),
	)
	return &sdui.UIResponse{Root: &root}
}

func main() {
	srv := buildServer(os.Stdin, os.Stdout, newIMBridge())
	_ = srv.Serve(context.Background())
}

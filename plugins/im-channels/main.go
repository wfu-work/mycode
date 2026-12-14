package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

func buildServer(in io.Reader, out io.Writer, br *imBridge) *sidecar.Server {
	srv := sidecar.NewServer(in, out)

	var bgCancel context.CancelFunc

	srv.OnInit(func(ctx context.Context, init sidecar.InitParams) error {
		br.attachHost(srv.Host())
		br.notifyUIDelta = func() {
			resp := br.renderView(sdui.ViewRequest{Kind: "settings", Route: "channels"})
			if resp != nil && resp.Root != nil {
				_ = srv.NotifyUIDelta(sdui.NodeDelta{
					TargetNodeID: "im-root",
					Op:           "replace",
					Node:         resp.Root,
				})
			}
		}
		br.loadPersistedState(ctx)
		br.applyConfig(init.Config)

		// Auto-start all enabled bots with live long-connections/long-pollers.
		for _, bot := range br.listAllBots() {
			if bot.Enabled {
				br.startBotRuntime(bot.ID)
			}
		}

		// Background deferred-delivery retry sweeper (Phase 3).
		bgCtx, cancel := context.WithCancel(context.Background())
		bgCancel = cancel
		go func() {
			tk := time.NewTicker(10 * time.Second)
			defer tk.Stop()
			for {
				select {
				case <-bgCtx.Done():
					return
				case <-tk.C:
					br.sweepDeferredRetries(bgCtx)
				}
			}
		}()
		return nil
	})

	srv.OnShutdown(func() {
		if bgCancel != nil {
			bgCancel()
		}
		br.stopAllRuntimes()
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

	srv.Handle("im.bots.list", func(_ context.Context, _ json.RawMessage) (any, error) {
		return map[string]any{"bots": br.listAllBots()}, nil
	})

	srv.Handle("im.bots.upsert", func(ctx context.Context, params json.RawMessage) (any, error) {
		var bot BotConfig
		if err := json.Unmarshal(params, &bot); err != nil || !isValidPlatform(bot.Platform) {
			return nil, &sidecar.RPCError{Code: sidecar.CodeInvalidParams, Message: "valid platform bot config required"}
		}
		saved := br.upsertBot(ctx, bot)
		if saved.Enabled {
			br.startBotRuntime(saved.ID)
		} else {
			br.stopBotRuntime(saved.ID)
		}
		return saved, nil
	})

	srv.Handle("im.bots.check", func(ctx context.Context, params json.RawMessage) (any, error) {
		var p struct {
			BotID string `json:"bot_id"`
		}
		if err := json.Unmarshal(params, &p); err != nil || strings.TrimSpace(p.BotID) == "" {
			return nil, &sidecar.RPCError{Code: sidecar.CodeInvalidParams, Message: "bot_id is required"}
		}
		res, err := br.checkBotConnection(ctx, p.BotID)
		if err != nil {
			return map[string]any{"ok": false, "error": err.Error()}, nil
		}
		return map[string]any{"ok": true, "status": res}, nil
	})

	srv.Handle("im.bots.remove", func(ctx context.Context, params json.RawMessage) (any, error) {
		var p struct {
			BotID string `json:"bot_id"`
		}
		if err := json.Unmarshal(params, &p); err != nil || strings.TrimSpace(p.BotID) == "" {
			return nil, &sidecar.RPCError{Code: sidecar.CodeInvalidParams, Message: "bot_id is required"}
		}
		return map[string]any{"removed": br.removeBot(ctx, p.BotID)}, nil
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
			deliverCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 25*time.Second)
			_, _ = br.HandleTurnCompleted(deliverCtx, req.ThreadID, reply, attachments)
			cancel()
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
		func(ctx context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
			return br.handleUIEvent(ctx, ev), nil
		},
	)
	return srv
}

func main() {
	br := newIMBridge()
	srv := buildServer(os.Stdin, os.Stdout, br)
	if err := srv.Serve(context.Background()); err != nil {
		fmt.Fprintf(os.Stderr, "mycode-im-channels fatal: %v\n", err)
		os.Exit(1)
	}
}

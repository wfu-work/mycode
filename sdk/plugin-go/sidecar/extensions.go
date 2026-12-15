package sidecar

import (
	"context"
	"encoding/json"
)

// HandleMentions mounts composer.mention_search and composer.mention_resolve handlers.
func (s *Server) HandleMentions(
	search func(ctx context.Context, req MentionSearchRequest) ([]MentionItem, error),
	resolve func(ctx context.Context, req MentionResolveRequest) (*MentionResolveResponse, error),
) {
	if search != nil {
		s.Handle("composer.mention_search", func(ctx context.Context, params json.RawMessage) (any, error) {
			var req MentionSearchRequest
			if len(params) > 0 {
				if err := json.Unmarshal(params, &req); err != nil {
					return nil, &RPCError{Code: CodeInvalidParams, Message: err.Error()}
				}
			}
			items, err := search(ctx, req)
			if err != nil {
				return nil, err
			}
			return MentionSearchResponse{Items: items}, nil
		})
	}
	if resolve != nil {
		s.Handle("composer.mention_resolve", func(ctx context.Context, params json.RawMessage) (any, error) {
			var req MentionResolveRequest
			if err := json.Unmarshal(params, &req); err != nil {
				return nil, &RPCError{Code: CodeInvalidParams, Message: err.Error()}
			}
			return resolve(ctx, req)
		})
	}
}

// HandleToolOutputRenderer mounts chat.render_tool_output for structured Arc SDUI tool cards.
func (s *Server) HandleToolOutputRenderer(fn func(ctx context.Context, req ToolOutputRenderRequest) (*ToolOutputRenderResponse, error)) {
	if fn == nil {
		return
	}
	s.Handle("chat.render_tool_output", func(ctx context.Context, params json.RawMessage) (any, error) {
		var req ToolOutputRenderRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, &RPCError{Code: CodeInvalidParams, Message: err.Error()}
		}
		return fn(ctx, req)
	})
}

// HandleComposerCommand mounts composer.invoke_command for plugin "/" slash commands.
func (s *Server) HandleComposerCommand(fn func(ctx context.Context, req ComposerCommandInvokeRequest) (*ComposerCommandInvokeResponse, error)) {
	if fn == nil {
		return
	}
	s.Handle("composer.invoke_command", func(ctx context.Context, params json.RawMessage) (any, error) {
		var req ComposerCommandInvokeRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, &RPCError{Code: CodeInvalidParams, Message: err.Error()}
		}
		return fn(ctx, req)
	})
}

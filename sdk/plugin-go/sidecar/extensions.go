package sidecar

import (
	"context"
	"encoding/json"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
)

// MentionSearchRequest matches MyCode's internal/contract/plugin.MentionSearchRequest JSON ABI.
type MentionSearchRequest struct {
	Prefix       string `json:"prefix,omitempty"`
	Query        string `json:"query"`
	ThreadID     string `json:"thread_id,omitempty"`
	RepoPath     string `json:"repo_path,omitempty"`
	WorktreePath string `json:"worktree_path,omitempty"`
	Limit        int    `json:"limit,omitempty"`
}

// MentionItem matches MyCode's internal/contract/plugin.MentionItem JSON ABI.
type MentionItem struct {
	ID              string `json:"id"`
	PluginID        string `json:"plugin_id,omitempty"`
	Prefix          string `json:"prefix"`
	Token           string `json:"token"`
	Label           string `json:"label"`
	Subtitle        string `json:"subtitle,omitempty"`
	Badge           string `json:"badge,omitempty"`
	ContextMarkdown string `json:"context_markdown,omitempty"`
}

type MentionSearchResponse struct {
	Items []MentionItem `json:"items"`
}

type MentionResolveRequest struct {
	Prefix       string `json:"prefix"`
	ID           string `json:"id"`
	Token        string `json:"token"`
	WorktreePath string `json:"worktree_path,omitempty"`
}

type MentionResolveResponse struct {
	Item            MentionItem `json:"item"`
	ContextMarkdown string      `json:"context_markdown"`
}

// ToolOutputRenderRequest matches MyCode's chat.tool_output.renderer JSON ABI.
type ToolOutputRenderRequest struct {
	ToolID       string `json:"tool_id"`
	ToolName     string `json:"tool_name"`
	ToolKind     string `json:"tool_kind,omitempty"`
	Command      string `json:"command,omitempty"`
	Output       string `json:"output"`
	MimeType     string `json:"mime_type,omitempty"`
	ExitCode     *int   `json:"exit_code,omitempty"`
	Failed       bool   `json:"failed,omitempty"`
	WorktreePath string `json:"worktree_path,omitempty"`
}

type ToolOutputRenderResponse struct {
	Handled bool         `json:"handled"`
	Title   string       `json:"title,omitempty"`
	Root    *sdui.UINode `json:"root,omitempty"`
}

type ComposerCommandInvokeRequest struct {
	Name         string `json:"name"`
	Args         string `json:"args,omitempty"`
	ThreadID     string `json:"thread_id,omitempty"`
	WorktreePath string `json:"worktree_path,omitempty"`
}

type ComposerCommandInvokeResponse struct {
	Handled       bool                  `json:"handled"`
	Prompt        string                `json:"prompt,omitempty"`
	Toast         *sdui.ToastMessage    `json:"toast,omitempty"`
	OpenPluginTab *sdui.PluginTabTarget `json:"open_plugin_tab,omitempty"`
	OpenInspector *sdui.InspectorTarget `json:"open_inspector,omitempty"`
}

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

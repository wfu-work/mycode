package plugin

import "mycode/internal/contract/sdui"

// MentionSearchRequest queries composer.ext plugins for @prefix:query suggestions.
type MentionSearchRequest struct {
	Prefix       string `json:"prefix,omitempty"` // e.g. "issue", "pr", "doc"; empty searches all providers
	Query        string `json:"query"`
	ThreadID     string `json:"thread_id,omitempty"`
	RepoPath     string `json:"repo_path,omitempty"`
	WorktreePath string `json:"worktree_path,omitempty"`
	Limit        int    `json:"limit,omitempty"`
}

// MentionItem represents one selectable @mention result returned by a plugin.
type MentionItem struct {
	ID              string `json:"id"`
	PluginID        string `json:"plugin_id,omitempty"`
	Prefix          string `json:"prefix"`                     // e.g. "issue", "pr", "doc"
	Token           string `json:"token"`                      // compact chip token e.g. "issue:ENG-142"
	Label           string `json:"label"`                      // primary display text
	Subtitle        string `json:"subtitle,omitempty"`         // secondary context
	Badge           string `json:"badge,omitempty"`            // optional short status tag e.g. "In Progress"
	ContextMarkdown string `json:"context_markdown,omitempty"` // optional inline context injected on send
}

// MentionSearchResponse wraps candidate mention results from a plugin.
type MentionSearchResponse struct {
	Items []MentionItem `json:"items"`
}

// MentionResolveRequest asks a plugin to expand a selected mention into prompt context.
type MentionResolveRequest struct {
	Prefix       string `json:"prefix"`
	ID           string `json:"id"`
	Token        string `json:"token"`
	WorktreePath string `json:"worktree_path,omitempty"`
}

// MentionResolveResponse returns the expanded Markdown context for an attached mention chip.
type MentionResolveResponse struct {
	Item            MentionItem `json:"item"`
	ContextMarkdown string      `json:"context_markdown"`
}

// ToolOutputRenderRequest passes a completed/expanded tool call to chat.tool_output.renderer plugins.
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

// ToolOutputRenderResponse lets a plugin take over rendering structured tool outputs with Arc SDUI.
type ToolOutputRenderResponse struct {
	Handled bool         `json:"handled"`
	Title   string       `json:"title,omitempty"`
	Root    *sdui.UINode `json:"root,omitempty"`
}

// ComposerCommandInvokeRequest dispatches a plugin-contributed "/" slash command.
type ComposerCommandInvokeRequest struct {
	Name         string `json:"name"`
	Args         string `json:"args,omitempty"`
	ThreadID     string `json:"thread_id,omitempty"`
	WorktreePath string `json:"worktree_path,omitempty"`
}

// ComposerCommandInvokeResponse controls how MyCode acts on a plugin slash command.
type ComposerCommandInvokeResponse struct {
	Handled       bool                  `json:"handled"`
	Prompt        string                `json:"prompt,omitempty"`
	Toast         *sdui.ToastMessage    `json:"toast,omitempty"`
	OpenPluginTab *sdui.PluginTabTarget `json:"open_plugin_tab,omitempty"`
	OpenInspector *sdui.InspectorTarget `json:"open_inspector,omitempty"`
}

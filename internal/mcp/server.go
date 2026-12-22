// Package mcp implements MyCode's built-in stdio JSON-RPC 2.0 MCP server
// (protocol version 2025-06-18), exposing workspace orchestration tools and
// cycle-guarded peer delegation tools to local or remote coding agents.
package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

const (
	// ProtocolVersion is the MCP protocol version advertised during initialize.
	ProtocolVersion = "2025-06-18"

	// MaxDelegationDepth bounds recursive ask_peer chains to prevent runaway loops.
	MaxDelegationDepth = 3

	maxScannerBufferBytes = 10 << 20 // 10 MiB per JSON-RPC line
)

// Options configures tool visibility and delegation safety guards for a stdio MCP session.
type Options struct {
	Version         string
	TasksOnly       bool
	WithPeers       bool
	WithBrowser     bool
	WithMobile      bool
	ThreadID        string
	FromAgent       string
	AccessMode      string
	DelegationDepth int
	CallChain       []string
}

// OptionsFromEnv populates unset Options fields from MYCODE_* environment variables.
func OptionsFromEnv(opts Options) Options {
	if !opts.WithMobile {
		if raw := strings.ToLower(strings.TrimSpace(os.Getenv("MYCODE_WITH_MOBILE"))); raw == "1" || raw == "true" || raw == "yes" {
			opts.WithMobile = true
		}
	}
	if opts.ThreadID == "" {
		opts.ThreadID = strings.TrimSpace(os.Getenv("MYCODE_THREAD"))
	}
	if opts.FromAgent == "" {
		opts.FromAgent = strings.TrimSpace(os.Getenv("MYCODE_FROM_AGENT"))
	}
	if opts.AccessMode == "" {
		opts.AccessMode = strings.TrimSpace(os.Getenv("MYCODE_ACCESS"))
	}
	if opts.DelegationDepth == 0 {
		if raw := strings.TrimSpace(os.Getenv("MYCODE_DELEGATION_DEPTH")); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n > 0 {
				opts.DelegationDepth = n
			}
		}
	}
	if len(opts.CallChain) == 0 {
		if raw := strings.TrimSpace(os.Getenv("MYCODE_CALL_CHAIN")); raw != "" {
			for _, part := range strings.Split(raw, ",") {
				if p := strings.ToLower(strings.TrimSpace(part)); p != "" {
					opts.CallChain = append(opts.CallChain, p)
				}
			}
		}
	}
	return opts
}

// ProjectSummary is the MCP view of a registered workspace repository.
type ProjectSummary struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Path       string `json:"path"`
	BaseBranch string `json:"base_branch,omitempty"`
}

// ThreadSummary is the MCP view of a workspace conversation/task thread.
type ThreadSummary struct {
	ID            string `json:"id"`
	RepoName      string `json:"repo_name,omitempty"`
	Title         string `json:"title"`
	Provider      string `json:"provider"`
	Model         string `json:"model,omitempty"`
	Status        string `json:"status"`
	WorkspaceMode string `json:"workspace_mode,omitempty"`
	Branch        string `json:"branch,omitempty"`
	WorktreePath  string `json:"worktree_path,omitempty"`
	UpdatedAt     string `json:"updated_at,omitempty"`
}

// MessageSummary is one message inside a thread transcript.
type MessageSummary struct {
	ID        string `json:"id"`
	Role      string `json:"role"`
	Text      string `json:"text"`
	Timestamp string `json:"timestamp,omitempty"`
}

// ThreadDetail includes thread metadata plus recent messages.
type ThreadDetail struct {
	ThreadSummary
	Messages []MessageSummary `json:"messages"`
}

// DeviceSummary represents a paired remote client or host endpoint.
type DeviceSummary struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	PairedAt   string `json:"paired_at,omitempty"`
	LastSeenAt string `json:"last_seen_at,omitempty"`
}

// PeerSummary represents a selectable agent provider that can answer ask_peer calls.
type PeerSummary struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Installed bool   `json:"installed"`
	Version   string `json:"version,omitempty"`
}

// RunThreadRequest describes parameters for launching a new workspace thread.
type RunThreadRequest struct {
	Project       string `json:"project"`
	Prompt        string `json:"prompt"`
	Agent         string `json:"agent,omitempty"`
	Model         string `json:"model,omitempty"`
	WorkspaceMode string `json:"workspace_mode,omitempty"`
	Wait          bool   `json:"wait,omitempty"`
}

// SayThreadRequest describes parameters for sending a follow-up prompt to a thread.
type SayThreadRequest struct {
	ThreadID string `json:"thread_id"`
	Prompt   string `json:"prompt"`
	Wait     bool   `json:"wait,omitempty"`
}

// AskPeerRequest describes a guarded delegation call to another agent peer.
type AskPeerRequest struct {
	Peer            string   `json:"peer"`
	Prompt          string   `json:"prompt"`
	Project         string   `json:"project,omitempty"`
	Wait            bool     `json:"wait,omitempty"`
	FromAgent       string   `json:"from_agent,omitempty"`
	DelegationDepth int      `json:"delegation_depth,omitempty"`
	CallChain       []string `json:"call_chain,omitempty"`
}

// AskPeerResponse carries the created/completed thread summary and latest assistant reply.
type AskPeerResponse struct {
	Thread ThreadSummary `json:"thread"`
	Reply  string        `json:"reply,omitempty"`
}

// Backend abstracts the underlying MyCode workspace runtime (HTTP server or in-process test double).
type Backend interface {
	ListProjects(ctx context.Context) ([]ProjectSummary, error)
	ListThreads(ctx context.Context, projectFilter, statusFilter string) ([]ThreadSummary, error)
	GetThread(ctx context.Context, threadID string, messageLimit int) (ThreadDetail, error)
	RunThread(ctx context.Context, req RunThreadRequest) (ThreadDetail, error)
	SayThread(ctx context.Context, req SayThreadRequest) (ThreadDetail, error)
	ListDevices(ctx context.Context) ([]DeviceSummary, error)
	ListPeers(ctx context.Context) ([]PeerSummary, error)
	AskPeer(ctx context.Context, req AskPeerRequest) (AskPeerResponse, error)
}

// PluginRPCBackend is an optional Backend extension that forwards domain RPC calls
// to active MyCode plugins (e.g. mycode-device-mirror) over the authenticated host API.
type PluginRPCBackend interface {
	CallPluginRPC(ctx context.Context, pluginID, method string, params any) (json.RawMessage, error)
}

// Server serves MCP JSON-RPC 2.0 requests over stdio streams.
type Server struct {
	browser browserSession
	backend Backend
	opts    Options
}

// NewServer constructs an MCP stdio server backed by backend.
func NewServer(backend Backend, opts Options) *Server {
	opts = OptionsFromEnv(opts)
	if opts.Version == "" {
		opts.Version = "dev"
	}
	return &Server{backend: backend, opts: opts}
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type toolDefinition struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

type toolCallParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
}

type toolCallResult struct {
	Structured map[string]any `json:"structuredContent,omitempty"`
	Content    []toolContent  `json:"content"`
	IsError    bool           `json:"isError,omitempty"`
}

type toolContent struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	Data     string `json:"data,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
}

// ServeStdio reads newline-delimited JSON-RPC 2.0 requests from in and writes
// JSON-RPC 2.0 responses to out until EOF or context cancellation.
func (s *Server) ServeStdio(ctx context.Context, in io.Reader, out io.Writer) error {
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 64*1024), maxScannerBufferBytes)
	enc := json.NewEncoder(out)
	enc.SetEscapeHTML(false)

	for scanner.Scan() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req rpcRequest
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			_ = enc.Encode(rpcResponse{
				JSONRPC: "2.0",
				Error:   &rpcError{Code: -32700, Message: "parse error: " + err.Error()},
			})
			continue
		}
		resp, shouldRespond := s.handleRequest(ctx, req)
		if !shouldRespond {
			continue
		}
		if err := enc.Encode(resp); err != nil {
			return err
		}
	}
	if err := scanner.Err(); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

func (s *Server) handleRequest(ctx context.Context, req rpcRequest) (rpcResponse, bool) {
	// Notifications omit ID and must not receive a response.
	isNotification := len(req.ID) == 0 || string(req.ID) == "null"

	switch req.Method {
	case "initialize":
		initResult := map[string]any{
			"protocolVersion": ProtocolVersion,
			"capabilities": map[string]any{
				"tools": map[string]any{},
			},
			"serverInfo": map[string]any{
				"name":    "mycode-mcp",
				"version": s.opts.Version,
			},
		}
		if s.opts.WithMobile && !s.opts.TasksOnly {
			initResult["instructions"] = mobileMCPInstructions
		}
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  initResult,
		}, true

	case "notifications/initialized", "notifications/cancelled":
		return rpcResponse{}, false

	case "ping":
		if isNotification {
			return rpcResponse{}, false
		}
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}, true

	case "tools/list":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"tools": s.toolDefinitions(),
			},
		}, true

	case "tools/call":
		var params toolCallParams
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &rpcError{Code: -32602, Message: "invalid tools/call params: " + err.Error()},
			}, true
		}
		res := s.dispatchTool(ctx, params.Name, params.Arguments)
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  res,
		}, true

	default:
		if isNotification {
			return rpcResponse{}, false
		}
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32601, Message: fmt.Sprintf("method not found: %s", req.Method)},
		}, true
	}
}

func (s *Server) toolDefinitions() []toolDefinition {
	tools := []toolDefinition{
		{
			Name:        "list_projects",
			Description: "List registered Git repositories and workspace directories in MyCode.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
		{
			Name:        "list_threads",
			Description: "List workspace agent threads with optional project or status filtering.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"project": map[string]any{"type": "string", "description": "Optional project name or path filter"},
					"status":  map[string]any{"type": "string", "description": "Optional status filter (idle, running, waiting, error)"},
				},
			},
		},
		{
			Name:        "get_thread",
			Description: "Inspect a specific thread's metadata and recent messages.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"thread_id"},
				"properties": map[string]any{
					"thread_id": map[string]any{"type": "string", "description": "Target thread ID"},
					"limit":     map[string]any{"type": "integer", "description": "Maximum number of trailing messages to include (default 20)"},
				},
			},
		},
		{
			Name:        "run_thread",
			Description: "Create and launch a new agent thread in a project workspace.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"prompt"},
				"properties": map[string]any{
					"project":        map[string]any{"type": "string", "description": "Project path or registered name (optional for quick chats)"},
					"prompt":         map[string]any{"type": "string", "description": "Initial task prompt"},
					"agent":          map[string]any{"type": "string", "description": "Provider name (e.g. claude, codex, antigravity, gemini)"},
					"model":          map[string]any{"type": "string", "description": "Optional model ID override"},
					"workspace_mode": map[string]any{"type": "string", "description": "worktree, main, or quick"},
					"wait":           map[string]any{"type": "boolean", "description": "Wait until the turn settles before returning"},
				},
			},
		},
		{
			Name:        "say_thread",
			Description: "Send a follow-up prompt to an existing MyCode thread.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"thread_id", "prompt"},
				"properties": map[string]any{
					"thread_id": map[string]any{"type": "string", "description": "Existing thread ID"},
					"prompt":    map[string]any{"type": "string", "description": "Follow-up prompt text"},
					"wait":      map[string]any{"type": "boolean", "description": "Wait until the turn settles before returning"},
				},
			},
		},
	}

	if !s.opts.TasksOnly {
		tools = append(tools, toolDefinition{
			Name:        "list_devices",
			Description: "List paired remote devices connected to this MyCode host.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		})
	}

	if s.opts.WithPeers && !s.opts.TasksOnly {
		tools = append(tools,
			toolDefinition{
				Name:        "list_peers",
				Description: "List available coding agent peers installed on this MyCode host.",
				InputSchema: map[string]any{
					"type":       "object",
					"properties": map[string]any{},
				},
			},
			toolDefinition{
				Name:        "ask_peer",
				Description: "Delegate a focused question or task to another installed coding agent peer (guarded against recursion cycles and max depth).",
				InputSchema: map[string]any{
					"type":     "object",
					"required": []string{"peer", "prompt"},
					"properties": map[string]any{
						"peer":    map[string]any{"type": "string", "description": "Target agent peer ID (e.g. codex, claude, gemini)"},
						"prompt":  map[string]any{"type": "string", "description": "Question or subtask for the peer"},
						"project": map[string]any{"type": "string", "description": "Optional project path or name for context"},
						"wait":    map[string]any{"type": "boolean", "description": "Wait for the peer's response (default true)"},
					},
				},
			},
		)
	}
	if s.opts.WithMobile && !s.opts.TasksOnly {
		tools = append(tools, mobileToolDefinitions()...)
	}
	if s.browserEnabled() {
		tools = append(tools, browserToolDefinitions()...)
	}
	return tools
}

func (s *Server) dispatchTool(ctx context.Context, name string, rawArgs json.RawMessage) toolCallResult {
	if s.backend == nil {
		return toolError("mcp backend is not configured")
	}

	switch name {
	case "list_projects":
		projects, err := s.backend.ListProjects(ctx)
		if err != nil {
			return toolError(err.Error())
		}
		return toolJSON(map[string]any{"projects": projects})

	case "list_threads":
		var args struct {
			Project string `json:"project"`
			Status  string `json:"status"`
		}
		if len(rawArgs) > 0 {
			_ = json.Unmarshal(rawArgs, &args)
		}
		threads, err := s.backend.ListThreads(ctx, args.Project, args.Status)
		if err != nil {
			return toolError(err.Error())
		}
		return toolJSON(map[string]any{"threads": threads})

	case "get_thread":
		var args struct {
			ThreadID string `json:"thread_id"`
			Limit    int    `json:"limit"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil || strings.TrimSpace(args.ThreadID) == "" {
			return toolError("thread_id is required")
		}
		if args.Limit <= 0 {
			args.Limit = 20
		}
		detail, err := s.backend.GetThread(ctx, strings.TrimSpace(args.ThreadID), args.Limit)
		if err != nil {
			return toolError(err.Error())
		}
		return toolJSON(detail)

	case "run_thread":
		var req RunThreadRequest
		if err := json.Unmarshal(rawArgs, &req); err != nil || strings.TrimSpace(req.Prompt) == "" {
			return toolError("prompt is required")
		}
		if s.opts.AccessMode == "readonly" {
			return toolError("run_thread is disabled under readonly access mode")
		}
		detail, err := s.backend.RunThread(ctx, req)
		if err != nil {
			return toolError(err.Error())
		}
		return toolJSON(detail)

	case "say_thread":
		var req SayThreadRequest
		if err := json.Unmarshal(rawArgs, &req); err != nil || strings.TrimSpace(req.ThreadID) == "" || strings.TrimSpace(req.Prompt) == "" {
			return toolError("thread_id and prompt are required")
		}
		if s.opts.AccessMode == "readonly" {
			return toolError("say_thread is disabled under readonly access mode")
		}
		detail, err := s.backend.SayThread(ctx, req)
		if err != nil {
			return toolError(err.Error())
		}
		return toolJSON(detail)

	case "list_devices":
		if s.opts.TasksOnly {
			return toolError("list_devices is disabled when --tasks-only is active")
		}
		devices, err := s.backend.ListDevices(ctx)
		if err != nil {
			return toolError(err.Error())
		}
		return toolJSON(map[string]any{"devices": devices})

	case "list_peers":
		if !s.opts.WithPeers || s.opts.TasksOnly {
			return toolError("list_peers requires --with-peers")
		}
		peers, err := s.backend.ListPeers(ctx)
		if err != nil {
			return toolError(err.Error())
		}
		return toolJSON(map[string]any{"peers": peers})

	case "ask_peer":
		if !s.opts.WithPeers || s.opts.TasksOnly {
			return toolError("ask_peer requires --with-peers")
		}
		var args struct {
			Peer    string `json:"peer"`
			Prompt  string `json:"prompt"`
			Project string `json:"project"`
			Wait    *bool  `json:"wait"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil || strings.TrimSpace(args.Peer) == "" || strings.TrimSpace(args.Prompt) == "" {
			return toolError("peer and prompt are required")
		}
		targetPeer := strings.ToLower(strings.TrimSpace(args.Peer))
		if err := s.validatePeerDelegation(targetPeer); err != nil {
			return toolError(err.Error())
		}
		wait := true
		if args.Wait != nil {
			wait = *args.Wait
		}
		nextChain := append([]string{}, s.opts.CallChain...)
		if from := strings.ToLower(strings.TrimSpace(s.opts.FromAgent)); from != "" && !containsLower(nextChain, from) {
			nextChain = append(nextChain, from)
		}
		nextChain = append(nextChain, targetPeer)

		res, err := s.backend.AskPeer(ctx, AskPeerRequest{
			Peer:            targetPeer,
			Prompt:          strings.TrimSpace(args.Prompt),
			Project:         strings.TrimSpace(args.Project),
			Wait:            wait,
			FromAgent:       s.opts.FromAgent,
			DelegationDepth: s.opts.DelegationDepth + 1,
			CallChain:       nextChain,
		})
		if err != nil {
			return toolError(err.Error())
		}
		return toolJSON(res)

	default:
		if strings.HasPrefix(name, "browser_") {
			return s.dispatchBrowserTool(ctx, name, rawArgs)
		}
		if strings.HasPrefix(name, "mobile_") {
			return s.dispatchMobileTool(ctx, name, rawArgs)
		}
		return toolError(fmt.Sprintf("unknown tool: %s", name))
	}
}

func (s *Server) validatePeerDelegation(targetPeer string) error {
	if s.opts.DelegationDepth >= MaxDelegationDepth {
		return fmt.Errorf("delegation depth limit reached (%d/%d); refusing further ask_peer", s.opts.DelegationDepth, MaxDelegationDepth)
	}
	from := strings.ToLower(strings.TrimSpace(s.opts.FromAgent))
	if from != "" && targetPeer == from {
		return fmt.Errorf("delegation cycle rejected: peer %q cannot delegate to itself", targetPeer)
	}
	if containsLower(s.opts.CallChain, targetPeer) {
		return fmt.Errorf("delegation cycle rejected: peer %q already in call chain [%s]", targetPeer, strings.Join(s.opts.CallChain, " -> "))
	}
	return nil
}

func containsLower(items []string, needle string) bool {
	for _, it := range items {
		if strings.ToLower(strings.TrimSpace(it)) == needle {
			return true
		}
	}
	return false
}

func toolJSON(v any) toolCallResult {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return toolError("marshal result: " + err.Error())
	}
	return toolCallResult{
		Content: []toolContent{{Type: "text", Text: string(b)}},
	}
}

func toolError(msg string) toolCallResult {
	return toolCallResult{
		Content: []toolContent{{Type: "text", Text: msg}},
		IsError: true,
	}
}

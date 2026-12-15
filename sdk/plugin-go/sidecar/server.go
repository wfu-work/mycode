// Package sidecar implements MyCode's L2 Sidecar JSON-Line JSON-RPC 2.0 over
// stdio transport, including concurrent request dispatch, correlated streaming
// notifications, graceful shutdown, and reverse HostClient RPC calls.
package sidecar

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
)

// HookStage stays assignment-compatible with string for existing SDK clients.
type HookStage = string

// Handler handles one JSON-RPC request method.
type Handler func(ctx context.Context, params json.RawMessage) (any, error)

// StreamHandler handles a streaming JSON-RPC request where emit pushes
// correlated stream frames to the host before returning the final RPC result.
type StreamHandler func(ctx context.Context, params json.RawMessage, emit func(payload any) error) (any, error)

// Server runs a MyCode L2 Sidecar plugin over stdio (or custom streams in tests).
type Server struct {
	in  io.Reader
	out io.Writer

	writeMu sync.Mutex
	writer  *bufio.Writer

	mu             sync.RWMutex
	handlers       map[string]Handler
	streamHandlers map[string]StreamHandler
	onInit         func(ctx context.Context, init InitParams) error
	onHealth       func(ctx context.Context) error
	onShutdown     func()
	initInfo       InitParams

	streamMu      sync.Mutex
	streamCancels map[string]context.CancelFunc

	nextRevID atomic.Int64
	revMu     sync.Mutex
	revWait   map[string]chan RPCMessage

	closed    chan struct{}
	closeOnce sync.Once
	wg        sync.WaitGroup
}

// NewServer creates a Sidecar server bound to os.Stdin / os.Stdout when nil.
func NewServer(in io.Reader, out io.Writer) *Server {
	if in == nil {
		in = os.Stdin
	}
	if out == nil {
		out = os.Stdout
	}
	return &Server{
		in:             in,
		out:            out,
		writer:         bufio.NewWriterSize(out, 64*1024),
		handlers:       make(map[string]Handler),
		streamHandlers: make(map[string]StreamHandler),
		streamCancels:  make(map[string]context.CancelFunc),
		revWait:        make(map[string]chan RPCMessage),
		closed:         make(chan struct{}),
	}
}

// OnInit registers a startup callback invoked on plugin.init.
func (s *Server) OnInit(fn func(ctx context.Context, init InitParams) error) {
	s.mu.Lock()
	s.onInit = fn
	s.mu.Unlock()
}

// OnHealth registers a custom readiness/health probe for plugin.health.
func (s *Server) OnHealth(fn func(ctx context.Context) error) {
	s.mu.Lock()
	s.onHealth = fn
	s.mu.Unlock()
}

// OnShutdown registers a cleanup callback executed when plugin.shutdown arrives.
func (s *Server) OnShutdown(fn func()) {
	s.mu.Lock()
	s.onShutdown = fn
	s.mu.Unlock()
}

// InitInfo returns the latest InitParams sent by the host.
func (s *Server) InitInfo() InitParams {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.initInfo
}

// Handle registers a standard request/response JSON-RPC method.
func (s *Server) Handle(method string, h Handler) {
	s.mu.Lock()
	s.handlers[method] = h
	s.mu.Unlock()
}

// HandleStream registers a streaming JSON-RPC method correlated via stream_id.
func (s *Server) HandleStream(method string, h StreamHandler) {
	s.mu.Lock()
	s.streamHandlers[method] = h
	s.mu.Unlock()
}

// HandleUI mounts ui.render_view and ui.handle_event handlers cleanly.
func (s *Server) HandleUI(
	render func(ctx context.Context, req sdui.ViewRequest) (*sdui.UIResponse, error),
	event func(ctx context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error),
) {
	if render != nil {
		s.Handle("ui.render_view", func(ctx context.Context, params json.RawMessage) (any, error) {
			var req sdui.ViewRequest
			if len(params) > 0 {
				if err := json.Unmarshal(params, &req); err != nil {
					return nil, &RPCError{Code: CodeInvalidParams, Message: err.Error()}
				}
			}
			return render(ctx, req)
		})
	}
	if event != nil {
		s.Handle("ui.handle_event", func(ctx context.Context, params json.RawMessage) (any, error) {
			var ev sdui.UIEvent
			if err := json.Unmarshal(params, &ev); err != nil {
				return nil, &RPCError{Code: CodeInvalidParams, Message: err.Error()}
			}
			return event(ctx, ev)
		})
	}
}

// HandleHook mounts the workspace.hook JSON-RPC handler.
func (s *Server) HandleHook(fn func(ctx context.Context, req HookRequest) (*HookDecision, error)) {
	s.Handle("workspace.hook", func(ctx context.Context, params json.RawMessage) (any, error) {
		var req HookRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, &RPCError{Code: CodeInvalidParams, Message: err.Error()}
		}
		return fn(ctx, req)
	})
}

// Host returns a HostClient for permission-gated reverse RPC calls back to MyCode.
func (s *Server) Host() *HostClient {
	return &HostClient{srv: s}
}

// Notify sends an unsolicited JSON-RPC notification to the host.
func (s *Server) Notify(method string, params any) error {
	var raw json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return err
		}
		raw = b
	}
	return s.writeMsg(RPCMessage{JSONRPC: "2.0", Method: method, Params: raw})
}

// NotifyUIDelta pushes an incremental Arc SDUI NodeDelta to the host UI.
func (s *Server) NotifyUIDelta(delta sdui.NodeDelta) error {
	return s.Notify("ui_delta", delta)
}

// EmitStreamFrame sends one correlated streaming frame notification to MyCode.
func (s *Server) EmitStreamFrame(method, streamID string, payload any) error {
	if method == "" {
		method = "stream_event"
	}
	pb, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return s.Notify(method, StreamFrame{StreamID: streamID, Payload: pb})
}

// Serve runs the JSON-Line read loop until EOF, plugin.shutdown, or ctx cancellation.
func (s *Server) Serve(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer s.closeAll()

	br := bufio.NewReaderSize(s.in, 64*1024)
	for {
		if ctx.Err() != nil {
			break
		}
		line, err := readLineBounded(br, MaxRPCLineBytes)
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return err
		}
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			continue
		}
		var msg RPCMessage
		if err := json.Unmarshal(trimmed, &msg); err != nil {
			continue
		}

		hasID := len(bytes.TrimSpace(msg.ID)) > 0 && !bytes.Equal(bytes.TrimSpace(msg.ID), []byte("null"))
		switch {
		case hasID && msg.Method == "":
			// Response to a plugin->host reverse RPC call.
			key := normalizeID(msg.ID)
			s.revMu.Lock()
			ch, ok := s.revWait[key]
			if ok {
				delete(s.revWait, key)
			}
			s.revMu.Unlock()
			if ok {
				ch <- msg
			}

		case !hasID && msg.Method != "":
			if msg.Method == "plugin.shutdown" {
				s.mu.RLock()
				fn := s.onShutdown
				s.mu.RUnlock()
				if fn != nil {
					fn()
				}
				cancel()
				s.wg.Wait()
				return nil
			}
			if msg.Method == "stream_cancel" {
				var p struct {
					StreamID string `json:"stream_id"`
				}
				if json.Unmarshal(msg.Params, &p) == nil && p.StreamID != "" {
					s.cancelStream(p.StreamID)
				}
			}

		case hasID && msg.Method != "":
			if msg.Method == "plugin.shutdown" {
				_ = s.writeResult(msg.ID, map[string]any{"ok": true}, nil)
				s.mu.RLock()
				fn := s.onShutdown
				s.mu.RUnlock()
				if fn != nil {
					fn()
				}
				cancel()
				s.wg.Wait()
				return nil
			}
			s.wg.Add(1)
			go func(req RPCMessage) {
				defer s.wg.Done()
				s.dispatchRequest(ctx, req)
			}(msg)
		}
	}
	s.wg.Wait()
	return nil
}

func (s *Server) dispatchRequest(parentCtx context.Context, req RPCMessage) {
	switch req.Method {
	case "plugin.init":
		var init InitParams
		if len(req.Params) > 0 {
			_ = json.Unmarshal(req.Params, &init)
		}
		s.mu.Lock()
		s.initInfo = init
		fn := s.onInit
		s.mu.Unlock()
		if fn != nil {
			if err := fn(parentCtx, init); err != nil {
				_ = s.writeResult(req.ID, nil, toRPCError(err))
				return
			}
		}
		_ = s.writeResult(req.ID, map[string]any{"ok": true}, nil)
		return

	case "plugin.health":
		s.mu.RLock()
		fn := s.onHealth
		s.mu.RUnlock()
		if fn != nil {
			if err := fn(parentCtx); err != nil {
				_ = s.writeResult(req.ID, nil, toRPCError(err))
				return
			}
		}
		_ = s.writeResult(req.ID, map[string]any{"ok": true}, nil)
		return
	}

	s.mu.RLock()
	sh := s.streamHandlers[req.Method]
	h := s.handlers[req.Method]
	s.mu.RUnlock()

	if sh != nil {
		var meta struct {
			StreamID string `json:"stream_id"`
		}
		_ = json.Unmarshal(req.Params, &meta)
		streamCtx, cancel := context.WithCancel(parentCtx)
		if meta.StreamID != "" {
			s.streamMu.Lock()
			s.streamCancels[meta.StreamID] = cancel
			s.streamMu.Unlock()
			defer func() {
				s.streamMu.Lock()
				delete(s.streamCancels, meta.StreamID)
				s.streamMu.Unlock()
				cancel()
			}()
		} else {
			defer cancel()
		}
		notifyMethod := "stream_event"
		if strings.HasPrefix(req.Method, "agent.") {
			notifyMethod = "agent.event"
		}
		emit := func(payload any) error {
			if meta.StreamID == "" {
				return s.Notify(notifyMethod, payload)
			}
			return s.EmitStreamFrame(notifyMethod, meta.StreamID, payload)
		}
		res, err := sh(streamCtx, req.Params, emit)
		if err != nil {
			_ = s.writeResult(req.ID, nil, toRPCError(err))
			return
		}
		if res == nil {
			res = map[string]any{"ok": true}
		}
		_ = s.writeResult(req.ID, res, nil)
		return
	}

	if h != nil {
		res, err := h(parentCtx, req.Params)
		if err != nil {
			_ = s.writeResult(req.ID, nil, toRPCError(err))
			return
		}
		_ = s.writeResult(req.ID, res, nil)
		return
	}

	_ = s.writeResult(req.ID, nil, &RPCError{Code: CodeMethodNotFound, Message: "method not found: " + req.Method})
}

func (s *Server) cancelStream(streamID string) {
	s.streamMu.Lock()
	cancel, ok := s.streamCancels[streamID]
	s.streamMu.Unlock()
	if ok && cancel != nil {
		cancel()
	}
}

func (s *Server) closeAll() {
	s.closeOnce.Do(func() {
		close(s.closed)
		s.revMu.Lock()
		for k, ch := range s.revWait {
			close(ch)
			delete(s.revWait, k)
		}
		s.revMu.Unlock()
		s.streamMu.Lock()
		for k, cancel := range s.streamCancels {
			cancel()
			delete(s.streamCancels, k)
		}
		s.streamMu.Unlock()
	})
}

func (s *Server) writeMsg(msg RPCMessage) error {
	if msg.JSONRPC == "" {
		msg.JSONRPC = "2.0"
	}
	b, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if _, err := s.writer.Write(b); err != nil {
		return err
	}
	if err := s.writer.WriteByte('\n'); err != nil {
		return err
	}
	return s.writer.Flush()
}

func (s *Server) writeResult(id json.RawMessage, result any, rpcErr *RPCError) error {
	msg := RPCMessage{JSONRPC: "2.0", ID: id}
	if rpcErr != nil {
		msg.Error = rpcErr
	} else {
		if result == nil {
			msg.Result = json.RawMessage("null")
		} else {
			b, err := json.Marshal(result)
			if err != nil {
				msg.Error = &RPCError{Code: CodeInternalError, Message: err.Error()}
			} else {
				msg.Result = b
			}
		}
	}
	return s.writeMsg(msg)
}

func toRPCError(err error) *RPCError {
	if err == nil {
		return nil
	}
	var re *RPCError
	if errors.As(err, &re) {
		return re
	}
	return &RPCError{Code: CodeInternalError, Message: err.Error()}
}

func normalizeID(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	var s string
	if json.Unmarshal(trimmed, &s) == nil {
		return s
	}
	return string(trimmed)
}

func readLineBounded(r *bufio.Reader, maxBytes int) ([]byte, error) {
	var buf []byte
	for {
		frag, isPrefix, err := r.ReadLine()
		if err != nil {
			return nil, err
		}
		if len(buf)+len(frag) > maxBytes {
			return nil, fmt.Errorf("sidecar: json-rpc frame exceeds %d bytes", maxBytes)
		}
		buf = append(buf, frag...)
		if !isPrefix {
			return buf, nil
		}
	}
}

// HostClient invokes permission-gated reverse RPCs on the MyCode host process.
type HostClient struct {
	srv *Server
}

func (c *HostClient) Call(ctx context.Context, method string, params any, out any) error {
	idStr := fmt.Sprintf("p-%d", c.srv.nextRevID.Add(1))
	idRaw, _ := json.Marshal(idStr)
	var rawParams json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return err
		}
		rawParams = b
	}
	ch := make(chan RPCMessage, 1)
	c.srv.revMu.Lock()
	select {
	case <-c.srv.closed:
		c.srv.revMu.Unlock()
		return errors.New("sidecar: server closed")
	default:
		c.srv.revWait[idStr] = ch
	}
	c.srv.revMu.Unlock()

	if err := c.srv.writeMsg(RPCMessage{
		JSONRPC: "2.0",
		ID:      idRaw,
		Method:  method,
		Params:  rawParams,
	}); err != nil {
		c.srv.revMu.Lock()
		delete(c.srv.revWait, idStr)
		c.srv.revMu.Unlock()
		return err
	}

	select {
	case <-ctx.Done():
		c.srv.revMu.Lock()
		delete(c.srv.revWait, idStr)
		c.srv.revMu.Unlock()
		return ctx.Err()
	case <-c.srv.closed:
		return errors.New("sidecar: server closed")
	case resp, ok := <-ch:
		if !ok {
			return errors.New("sidecar: connection closed")
		}
		if resp.Error != nil {
			return resp.Error
		}
		if out != nil && len(resp.Result) > 0 && !bytes.Equal(bytes.TrimSpace(resp.Result), []byte("null")) {
			return json.Unmarshal(resp.Result, out)
		}
		return nil
	}
}

func (c *HostClient) Log(level, msg string) {
	_ = c.srv.Notify("log", map[string]any{"level": level, "message": msg})
}

func (c *HostClient) ConfigGet(ctx context.Context, key string) (map[string]any, error) {
	var out map[string]any
	err := c.Call(ctx, "host.config.get", map[string]any{"key": key}, &out)
	return out, err
}

func (c *HostClient) KVGet(ctx context.Context, collection, key string) ([]byte, int64, bool, error) {
	var resp struct {
		Value   []byte `json:"value"`
		Version int64  `json:"version"`
		Found   bool   `json:"found"`
	}
	if err := c.Call(ctx, "host.kv.get", map[string]any{"collection": collection, "key": key}, &resp); err != nil {
		return nil, 0, false, err
	}
	return resp.Value, resp.Version, resp.Found, nil
}

func (c *HostClient) KVPut(ctx context.Context, collection, key string, value []byte, expectedVer *int64, ttlSeconds int64) (int64, error) {
	req := map[string]any{"collection": collection, "key": key, "value": value}
	if expectedVer != nil {
		req["expected_version"] = *expectedVer
	}
	if ttlSeconds > 0 {
		req["ttl_seconds"] = ttlSeconds
	}
	var resp struct {
		Version int64 `json:"version"`
	}
	if err := c.Call(ctx, "host.kv.put", req, &resp); err != nil {
		return 0, err
	}
	return resp.Version, nil
}

func (c *HostClient) KVDelete(ctx context.Context, collection, key string) error {
	return c.Call(ctx, "host.kv.delete", map[string]any{"collection": collection, "key": key}, nil)
}

func (c *HostClient) Notify(ctx context.Context, title, body string, tone sdui.Tone) error {
	return c.Call(ctx, "host.notify", map[string]any{"title": title, "body": body, "tone": tone}, nil)
}

// WorkspaceInfo queries registered workspace repositories (requires workspace.read).
func (c *HostClient) WorkspaceInfo(ctx context.Context) (*WorkspaceSnapshot, error) {
	var out WorkspaceSnapshot
	if err := c.Call(ctx, "host.workspace.info", map[string]any{}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// SessionInfo queries read-only telemetry for the active or requested thread (requires session.read).
func (c *HostClient) SessionInfo(ctx context.Context, threadID string) (*SessionSnapshot, error) {
	req := map[string]any{}
	if strings.TrimSpace(threadID) != "" {
		req["thread_id"] = strings.TrimSpace(threadID)
	}
	var out SessionSnapshot
	if err := c.Call(ctx, "host.session.info", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListLiveSessions queries the sanitized live status of all workspace sessions (requires session.read).
func (c *HostClient) ListLiveSessions(ctx context.Context) (*LiveSessionsSnapshot, error) {
	var out LiveSessionsSnapshot
	if err := c.Call(ctx, "host.sessions.list", map[string]any{}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListWorkspaceDir lists immediate entries inside a registered repo/worktree dir (requires workspace.read).
func (c *HostClient) ListWorkspaceDir(ctx context.Context, root, relDir string) ([]WorkspaceDirEntry, error) {
	var resp struct {
		Entries []WorkspaceDirEntry `json:"entries"`
	}
	req := map[string]any{
		"root":    root,
		"rel_dir": relDir,
	}
	if err := c.Call(ctx, "host.workspace.list_dir", req, &resp); err != nil {
		return nil, err
	}
	return resp.Entries, nil
}

// RemoteBridgeEndpoint retrieves the host's private loopback WorkspaceBackend endpoint
// (requires the high-risk remote.bridge permission).
func (c *HostClient) RemoteBridgeEndpoint(ctx context.Context) (*RemoteBridgeEndpoint, error) {
	var out RemoteBridgeEndpoint
	if err := c.Call(ctx, "host.remote.endpoint", map[string]any{}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// TaskDispatch dispatches a scheduled prompt directly to MyCode's desktop workspace
// (requires the task.cron permission).
func (c *HostClient) TaskDispatch(ctx context.Context, req TaskDispatchRequest) (*TaskDispatchResult, error) {
	var out TaskDispatchResult
	if err := c.Call(ctx, "host.task.dispatch", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ReadWorkspaceFile reads a relative file inside a registered repo/worktree root (requires workspace.read).
func (c *HostClient) ReadWorkspaceFile(ctx context.Context, root, relPath string, maxBytes int64) ([]byte, error) {
	var resp struct {
		Data []byte `json:"data"`
	}
	req := map[string]any{
		"root":     root,
		"rel_path": relPath,
	}
	if maxBytes > 0 {
		req["max_bytes"] = maxBytes
	}
	if err := c.Call(ctx, "host.workspace.read_file", req, &resp); err != nil {
		return nil, err
	}
	return resp.Data, nil
}

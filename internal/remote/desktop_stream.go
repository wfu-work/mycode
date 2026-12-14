package remote

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"mycode/internal/core"
)

// desktopRPCRequest is one JSON-RPC 2.0 command sent to POST /api/v1/desktop/rpc.
type desktopRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type desktopRPCResponse struct {
	JSONRPC string           `json:"jsonrpc"`
	ID      json.RawMessage  `json:"id,omitempty"`
	Result  any              `json:"result,omitempty"`
	Error   *desktopRPCError `json:"error,omitempty"`
}

type desktopRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// handleDesktopSubscribe streams an initial workspace snapshot followed by
// real-time incremental core.Event deltas over SSE (`GET /api/v1/desktop/subscribe`).
// Clients reconnecting with `?since=<seq>` receive only missed deltas unless
// the ring buffer overflowed, in which case a fresh `event: snapshot` is sent.
func (s *Server) handleDesktopSubscribe(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSONError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}

	var since uint64
	hasSince := false
	if raw := strings.TrimSpace(r.URL.Query().Get("since")); raw != "" {
		if v, err := strconv.ParseUint(raw, 10, 64); err == nil {
			since = v
			hasSince = true
		}
	} else if raw := strings.TrimSpace(r.Header.Get("Last-Event-ID")); raw != "" {
		if v, err := strconv.ParseUint(raw, 10, 64); err == nil {
			since = v
			hasSince = true
		}
	}

	replay, resync, ch, unsub := s.engine.Bus().Subscribe(since)
	defer unsub()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	// Send initial full snapshot on fresh connect or ring overflow; otherwise replay deltas.
	if !hasSince || resync {
		snap := s.engine.Snapshot()
		if raw, err := json.Marshal(snap); err == nil {
			_, _ = fmt.Fprintf(w, "id: %d\nevent: snapshot\ndata: %s\n\n", snap.EventSeq, raw)
			flusher.Flush()
		}
	} else {
		_, _ = fmt.Fprint(w, ": connected\n\n")
		for _, ev := range replay {
			writeDesktopDeltaEvent(w, ev)
		}
		flusher.Flush()
	}

	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case ev, open := <-ch:
			if !open {
				return
			}
			writeDesktopDeltaEvent(w, ev)
			flusher.Flush()
		case <-ticker.C:
			_, _ = fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

func writeDesktopDeltaEvent(w http.ResponseWriter, ev core.Event) {
	raw, err := json.Marshal(ev)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(w, "id: %d\nevent: delta\ndata: %s\n\n", ev.Seq, raw)
}

// handleDesktopRPC handles multiplexed JSON-RPC 2.0 state mutations & queries
// over `POST /api/v1/desktop/rpc`, pairing cleanly with `/api/v1/desktop/subscribe`.
func (s *Server) handleDesktopRPC(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	var req desktopRPCRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, desktopRPCResponse{
			JSONRPC: "2.0",
			Error:   &desktopRPCError{Code: -32700, Message: "parse error"},
		})
		return
	}

	res, rpcErr := s.dispatchDesktopRPC(r.Context(), req.Method, req.Params)
	resp := desktopRPCResponse{
		JSONRPC: "2.0",
		ID:      req.ID,
		Result:  res,
		Error:   rpcErr,
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) dispatchDesktopRPC(ctx context.Context, method string, rawParams json.RawMessage) (any, *desktopRPCError) {
	switch method {
	case "snapshot":
		return s.engine.Snapshot(), nil

	case "repo.register":
		var p struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.Path) == "" {
			return nil, &desktopRPCError{Code: -32602, Message: "path is required"}
		}
		repo, err := s.engine.RegisterRepo(ctx, p.Path)
		if err != nil {
			return nil, &desktopRPCError{Code: -32000, Message: err.Error()}
		}
		return repo, nil

	case "thread.create":
		var in core.CreateThreadInput
		if err := json.Unmarshal(rawParams, &in); err != nil {
			return nil, &desktopRPCError{Code: -32602, Message: "invalid thread.create params"}
		}
		th, err := s.engine.CreateThread(ctx, in)
		if err != nil {
			return nil, &desktopRPCError{Code: -32000, Message: err.Error()}
		}
		return th, nil

	case "thread.get":
		var p struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.ID) == "" {
			return nil, &desktopRPCError{Code: -32602, Message: "id is required"}
		}
		th, err := s.engine.ThreadByID(p.ID)
		if err != nil {
			return nil, &desktopRPCError{Code: -32000, Message: err.Error()}
		}
		return th, nil

	case "thread.send":
		var p struct {
			ThreadID string                `json:"thread_id"`
			Input    core.SendMessageInput `json:"input"`
			Text     string                `json:"text"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.ThreadID) == "" {
			return nil, &desktopRPCError{Code: -32602, Message: "thread_id is required"}
		}
		if p.Input.Text == "" && p.Text != "" {
			p.Input.Text = p.Text
		}
		msg, err := s.engine.SendMessage(ctx, p.ThreadID, p.Input)
		if err != nil {
			return nil, &desktopRPCError{Code: -32000, Message: err.Error()}
		}
		return msg, nil

	case "thread.cancel":
		var p struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.ID) == "" {
			return nil, &desktopRPCError{Code: -32602, Message: "id is required"}
		}
		if err := s.engine.CancelThread(p.ID); err != nil {
			return nil, &desktopRPCError{Code: -32000, Message: err.Error()}
		}
		return map[string]any{"ok": true}, nil

	case "thread.update":
		var p struct {
			ID    string                 `json:"id"`
			Input core.UpdateThreadInput `json:"input"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.ID) == "" {
			return nil, &desktopRPCError{Code: -32602, Message: "id is required"}
		}
		th, err := s.engine.UpdateThread(ctx, p.ID, p.Input)
		if err != nil {
			return nil, &desktopRPCError{Code: -32000, Message: err.Error()}
		}
		return th, nil

	case "approval.resolve":
		var p struct {
			ID       string `json:"id"`
			Decision string `json:"decision"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil || strings.TrimSpace(p.ID) == "" {
			return nil, &desktopRPCError{Code: -32602, Message: "id and decision are required"}
		}
		ap, err := s.engine.ResolveApproval(p.ID, p.Decision)
		if err != nil {
			return nil, &desktopRPCError{Code: -32000, Message: err.Error()}
		}
		return ap, nil

	default:
		return nil, &desktopRPCError{Code: -32601, Message: fmt.Sprintf("method not found: %s", method)}
	}
}

// DesktopStreamClient connects a remote desktop or CLI observer to a MyCode server's
// incremental SSE state stream (/api/v1/desktop/subscribe) and JSON-RPC channel (/api/v1/desktop/rpc).
type DesktopStreamClient struct {
	BaseURL string
	Token   string
	HTTP    *http.Client
	rpcSeq  atomic.Uint64
}

// NewDesktopStreamClient creates a client targeting baseURL with Bearer auth.
func NewDesktopStreamClient(baseURL, token string) *DesktopStreamClient {
	return &DesktopStreamClient{
		BaseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		Token:   strings.TrimSpace(token),
	}
}

var (
	defaultDesktopRPCHTTPClient    = &http.Client{Timeout: 20 * time.Second}
	defaultDesktopStreamHTTPClient = &http.Client{
		Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			ResponseHeaderTimeout: 15 * time.Second,
		},
	}
)

func (c *DesktopStreamClient) rpcHTTPClient() *http.Client {
	if c != nil && c.HTTP != nil {
		return c.HTTP
	}
	return defaultDesktopRPCHTTPClient
}

func (c *DesktopStreamClient) streamHTTPClient() *http.Client {
	if c != nil && c.HTTP != nil {
		return c.HTTP
	}
	return defaultDesktopStreamHTTPClient
}

// Call invokes one method over POST /api/v1/desktop/rpc and unmarshals result into out.
func (c *DesktopStreamClient) Call(ctx context.Context, method string, params any, out any) error {
	seq := c.rpcSeq.Add(1)
	idRaw, _ := json.Marshal(seq)
	var paramsRaw json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return err
		}
		paramsRaw = b
	}
	payload, err := json.Marshal(desktopRPCRequest{
		JSONRPC: "2.0",
		ID:      idRaw,
		Method:  method,
		Params:  paramsRaw,
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/api/v1/desktop/rpc", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.rpcHTTPClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("desktop rpc HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var rpcResp struct {
		Result json.RawMessage  `json:"result"`
		Error  *desktopRPCError `json:"error"`
	}
	if err := json.Unmarshal(body, &rpcResp); err != nil {
		return err
	}
	if rpcResp.Error != nil {
		return fmt.Errorf("desktop rpc error %d: %s", rpcResp.Error.Code, rpcResp.Error.Message)
	}
	if out != nil && len(rpcResp.Result) > 0 {
		return json.Unmarshal(rpcResp.Result, out)
	}
	return nil
}

// Subscribe streams initial snapshot and incremental core.Event deltas until ctx is canceled.
func (c *DesktopStreamClient) Subscribe(
	ctx context.Context,
	sinceSeq uint64,
	onSnapshot func(core.Snapshot),
	onDelta func(core.Event),
) error {
	endpoint := c.BaseURL + "/api/v1/desktop/subscribe"
	if sinceSeq > 0 {
		endpoint += "?since=" + strconv.FormatUint(sinceSeq, 10)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "text/event-stream")
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.streamHTTPClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("desktop subscribe HTTP %d", resp.StatusCode)
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 64*1024), 16<<20)

	var eventName string
	var dataLines []string
	dispatch := func() {
		if len(dataLines) == 0 {
			eventName = ""
			return
		}
		payload := strings.Join(dataLines, "\n")
		switch eventName {
		case "snapshot":
			var snap core.Snapshot
			if json.Unmarshal([]byte(payload), &snap) == nil && onSnapshot != nil {
				onSnapshot(snap)
			}
		case "delta":
			var ev core.Event
			if json.Unmarshal([]byte(payload), &ev) == nil && onDelta != nil {
				onDelta(ev)
			}
		}
		eventName = ""
		dataLines = nil
	}

	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			dispatch()
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if rest, ok := strings.CutPrefix(line, "event:"); ok {
			eventName = strings.TrimSpace(rest)
		} else if rest, ok := strings.CutPrefix(line, "data:"); ok {
			dataLines = append(dataLines, strings.TrimSpace(rest))
		}
	}
	if err := scanner.Err(); err != nil && !errors.Is(err, context.Canceled) {
		return err
	}
	return ctx.Err()
}

package sidecar

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
)

// Standard and host-defined JSON-RPC 2.0 error codes.
const (
	CodeParseError       = -32700
	CodeInvalidRequest   = -32600
	CodeMethodNotFound   = -32601
	CodeInvalidParams    = -32602
	CodeInternalError    = -32603
	CodePermissionDenied = -32001
	CodeConflict         = -32002
	CodeNotFound         = -32003
)

const maxRPCLineBytes = 16 << 20 // 16 MiB per JSON-Line frame

// RPCError models a JSON-RPC 2.0 error object.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *RPCError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("rpc error (%d): %s", e.Code, e.Message)
}

// RPCMessage is a framed JSON-RPC 2.0 message transported as a single JSON line.
type RPCMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

type streamFrameParams struct {
	StreamID string          `json:"stream_id"`
	Payload  json.RawMessage `json:"payload"`
}

type activeStream struct {
	ch     chan json.RawMessage
	cancel <-chan struct{}
}

// ReverseHandler processes a plugin-to-host JSON-RPC request.
type ReverseHandler func(ctx context.Context, method string, params json.RawMessage) (any, *RPCError)

// NotifyHandler processes a plugin-to-host notification (other than stream_event).
type NotifyHandler func(method string, params json.RawMessage)

type rpcConn struct {
	reader   *bufio.Reader
	writerMu sync.Mutex
	writer   *bufio.Writer

	nextID atomic.Int64

	pendingMu sync.Mutex
	pending   map[string]chan RPCMessage

	streamMu sync.RWMutex
	streams  map[string]*activeStream

	reverseHandler ReverseHandler
	notifyHandler  NotifyHandler
	onParseError   func(line string, err error)

	closed    chan struct{}
	closeOnce sync.Once
	closeErr  error
	baseCtx   context.Context
	cancelCtx context.CancelFunc
}

func newRPCConn(r io.Reader, w io.Writer, rev ReverseHandler, notify NotifyHandler, onParseErr func(string, error)) *rpcConn {
	baseCtx, cancel := context.WithCancel(context.Background())
	c := &rpcConn{
		reader:         bufio.NewReaderSize(r, 64*1024),
		writer:         bufio.NewWriterSize(w, 64*1024),
		pending:        make(map[string]chan RPCMessage),
		streams:        make(map[string]*activeStream),
		reverseHandler: rev,
		notifyHandler:  notify,
		onParseError:   onParseErr,
		closed:         make(chan struct{}),
		baseCtx:        baseCtx,
		cancelCtx:      cancel,
	}
	go c.readLoop()
	return c
}

func (c *rpcConn) Close() {
	c.closeWithErr(errors.New("sidecar: rpc connection closed"))
}

func (c *rpcConn) closeWithErr(err error) {
	c.closeOnce.Do(func() {
		c.closeErr = err
		c.cancelCtx()
		close(c.closed)

		c.pendingMu.Lock()
		for id, ch := range c.pending {
			close(ch)
			delete(c.pending, id)
		}
		c.pendingMu.Unlock()
	})
}

func (c *rpcConn) Done() <-chan struct{} {
	return c.closed
}

func (c *rpcConn) writeMsg(msg RPCMessage) error {
	if msg.JSONRPC == "" {
		msg.JSONRPC = "2.0"
	}
	b, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	c.writerMu.Lock()
	defer c.writerMu.Unlock()
	if _, err := c.writer.Write(b); err != nil {
		return err
	}
	if err := c.writer.WriteByte('\n'); err != nil {
		return err
	}
	return c.writer.Flush()
}

// Notify sends a fire-and-forget JSON-RPC 2.0 notification.
func (c *rpcConn) Notify(method string, params any) error {
	var rawParams json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return err
		}
		rawParams = b
	}
	return c.writeMsg(RPCMessage{
		JSONRPC: "2.0",
		Method:  method,
		Params:  rawParams,
	})
}

// Call sends a JSON-RPC 2.0 request and awaits the correlated response.
func (c *rpcConn) Call(ctx context.Context, method string, params any, resultOut any) error {
	select {
	case <-c.closed:
		return c.closeErr
	default:
	}

	idNum := c.nextID.Add(1)
	idKey := fmt.Sprintf("%d", idNum)
	idRaw := json.RawMessage(idKey)

	var rawParams json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return fmt.Errorf("sidecar: marshal params for %s: %w", method, err)
		}
		rawParams = b
	}

	respCh := make(chan RPCMessage, 1)
	c.pendingMu.Lock()
	select {
	case <-c.closed:
		c.pendingMu.Unlock()
		return c.closeErr
	default:
		c.pending[idKey] = respCh
	}
	c.pendingMu.Unlock()

	if err := c.writeMsg(RPCMessage{
		JSONRPC: "2.0",
		ID:      idRaw,
		Method:  method,
		Params:  rawParams,
	}); err != nil {
		c.pendingMu.Lock()
		delete(c.pending, idKey)
		c.pendingMu.Unlock()
		return fmt.Errorf("sidecar: write rpc request %s: %w", method, err)
	}

	select {
	case <-ctx.Done():
		c.pendingMu.Lock()
		delete(c.pending, idKey)
		c.pendingMu.Unlock()
		return ctx.Err()
	case <-c.closed:
		return c.closeErr
	case resp, ok := <-respCh:
		if !ok {
			return c.closeErr
		}
		if resp.Error != nil {
			return resp.Error
		}
		if resultOut != nil && len(resp.Result) > 0 && !bytes.Equal(bytes.TrimSpace(resp.Result), []byte("null")) {
			if err := json.Unmarshal(resp.Result, resultOut); err != nil {
				return fmt.Errorf("sidecar: decode rpc result for %s: %w", method, err)
			}
		}
		return nil
	}
}

func (c *rpcConn) RegisterStream(streamID string, ch chan json.RawMessage, cancel <-chan struct{}) {
	c.streamMu.Lock()
	c.streams[streamID] = &activeStream{ch: ch, cancel: cancel}
	c.streamMu.Unlock()
}

func (c *rpcConn) UnregisterStream(streamID string) {
	c.streamMu.Lock()
	delete(c.streams, streamID)
	c.streamMu.Unlock()
}

func (c *rpcConn) readLoop() {
	for {
		line, err := readBoundedLine(c.reader, maxRPCLineBytes)
		if err != nil {
			c.closeWithErr(err)
			return
		}
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			continue
		}

		var msg RPCMessage
		if err := json.Unmarshal(trimmed, &msg); err != nil {
			if c.onParseError != nil {
				c.onParseError(string(trimmed), err)
			}
			continue
		}

		hasID := len(bytes.TrimSpace(msg.ID)) > 0 && !bytes.Equal(bytes.TrimSpace(msg.ID), []byte("null"))
		switch {
		case hasID && msg.Method == "":
			key := normalizeID(msg.ID)
			c.pendingMu.Lock()
			ch, ok := c.pending[key]
			if ok {
				delete(c.pending, key)
			}
			c.pendingMu.Unlock()
			if ok {
				ch <- msg
			}

		case hasID && msg.Method != "":
			go c.handleReverse(msg)

		case !hasID && msg.Method != "":
			if msg.Method == "stream_event" || msg.Method == "agent.event" {
				c.dispatchStreamEvent(msg.Params)
			} else if c.notifyHandler != nil {
				c.notifyHandler(msg.Method, msg.Params)
			}
		}
	}
}

func (c *rpcConn) handleReverse(req RPCMessage) {
	var (
		res    any
		rpcErr *RPCError
	)
	if c.reverseHandler == nil {
		rpcErr = &RPCError{Code: CodeMethodNotFound, Message: "reverse callbacks not enabled"}
	} else {
		res, rpcErr = c.reverseHandler(c.baseCtx, req.Method, req.Params)
	}
	reply := RPCMessage{
		JSONRPC: "2.0",
		ID:      req.ID,
	}
	if rpcErr != nil {
		reply.Error = rpcErr
	} else {
		b, err := json.Marshal(res)
		if err != nil {
			reply.Error = &RPCError{Code: CodeInternalError, Message: err.Error()}
		} else {
			reply.Result = b
		}
	}
	_ = c.writeMsg(reply)
}

func (c *rpcConn) dispatchStreamEvent(params json.RawMessage) {
	var p streamFrameParams
	if err := json.Unmarshal(params, &p); err != nil || p.StreamID == "" {
		return
	}
	c.streamMu.RLock()
	st := c.streams[p.StreamID]
	c.streamMu.RUnlock()
	if st == nil {
		return
	}
	payload := p.Payload
	if len(payload) == 0 {
		payload = params
	}
	select {
	case st.ch <- payload:
	case <-st.cancel:
	case <-c.closed:
	}
}

func normalizeID(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	var s string
	if err := json.Unmarshal(trimmed, &s); err == nil {
		return s
	}
	return string(trimmed)
}

func readBoundedLine(r *bufio.Reader, maxBytes int) ([]byte, error) {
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

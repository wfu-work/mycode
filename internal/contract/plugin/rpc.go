package plugin

import (
	"encoding/json"
	"fmt"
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

const MaxRPCLineBytes = 16 << 20 // 16 MiB per JSON-Line frame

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

// InitParams carries plugin startup configuration sent by MyCode on plugin.init.
type InitParams struct {
	PluginID    string         `json:"plugin_id"`
	Config      map[string]any `json:"config,omitempty"`
	Permissions []string       `json:"permissions,omitempty"`
	WorkDir     string         `json:"work_dir,omitempty"`
}

// StreamFrame wraps a stream_event or agent.event notification.
type StreamFrame struct {
	Payload  json.RawMessage `json:"payload"`
	StreamID string          `json:"stream_id"`
}

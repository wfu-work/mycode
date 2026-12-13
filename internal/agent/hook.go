package agent

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// HookEvent is emitted by HookServer when a local agent invokes MyCode's
// loopback hook endpoint (PreToolUse, Notification, or Stop).
type HookEvent struct {
	ThreadID     string
	EventName    string // "PreToolUse", "Notification", "Stop"
	SessionID    string
	SessionToken string
	ToolName     string
	Command      string
	Message      string
	ApprovalID   string
	Blocking     bool
}

// HookServer listens on 127.0.0.1 for local CLI agent hook callbacks and
// supports both fire-and-forget status notifications and interactive blocking
// approval decisions (?wait=1).
type HookServer struct {
	ln     net.Listener
	srv    *http.Server
	addr   string
	secret string
	onHook func(HookEvent)

	mu      sync.Mutex
	seq     int
	prefix  string
	pending map[string]chan bool
}

// StartHookServer binds 127.0.0.1:<port> (falling back to an ephemeral port if
// port is busy or empty) and begins serving hook POST callbacks.
func StartHookServer(port string, onHook func(HookEvent)) (*HookServer, error) {
	bind := "127.0.0.1:" + strings.TrimSpace(port)
	if strings.TrimSpace(port) == "" {
		bind = "127.0.0.1:0"
	}
	ln, err := net.Listen("tcp", bind)
	if err != nil {
		// Fall back to any free loopback port so multiple MyCode instances never crash.
		ln, err = net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return nil, err
		}
	}

	hs := &HookServer{
		ln:      ln,
		addr:    ln.Addr().String(),
		secret:  rand.Text(),
		onHook:  onHook,
		pending: map[string]chan bool{},
		prefix:  rand.Text(),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	mux.HandleFunc("/hook/", hs.handleHook)

	hs.srv = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		_ = hs.srv.Serve(ln)
	}()
	return hs, nil
}

// BaseURL returns the base loopback URL (e.g. "http://127.0.0.1:54912").
func (s *HookServer) BaseURL() string {
	if s == nil {
		return ""
	}
	return "http://" + s.addr
}

// AuthToken returns the per-process cryptographic token authenticating local hook callbacks.
func (s *HookServer) AuthToken() string {
	if s == nil {
		return ""
	}
	return s.secret
}

// ThreadURL returns the per-thread capability hook callback URL passed via MYCODE_HOOK_URL.
func (s *HookServer) ThreadURL(threadID string) string {
	if s == nil {
		return ""
	}
	return fmt.Sprintf("http://%s/hook/%s/%s", s.addr, s.secret, threadID)
}

// ResolveApproval unblocks a waiting PreToolUse hook request with approve/deny.
func (s *HookServer) ResolveApproval(approvalID string, approved bool) bool {
	if s == nil || approvalID == "" {
		return false
	}
	s.mu.Lock()
	ch, ok := s.pending[approvalID]
	if ok {
		delete(s.pending, approvalID)
	}
	s.mu.Unlock()
	if ok {
		select {
		case ch <- approved:
		default:
		}
		return true
	}
	return false
}

// Close shuts down the loopback hook server and unblocks any pending hooks.
func (s *HookServer) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	for id, ch := range s.pending {
		close(ch)
		delete(s.pending, id)
	}
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return s.srv.Shutdown(ctx)
}

type hookPayload struct {
	HookEventName string          `json:"hook_event_name"`
	Event         string          `json:"event"`
	SessionID     string          `json:"session_id"`
	ToolName      string          `json:"tool_name"`
	Command       string          `json:"command"`
	Message       string          `json:"message"`
	ToolInput     json.RawMessage `json:"tool_input"`
}

func (s *HookServer) authenticateHookRequest(r *http.Request) (threadID string, ok bool) {
	rest := strings.TrimPrefix(r.URL.Path, "/hook/")
	if s.secret == "" {
		return rest, true
	}
	want := []byte(s.secret)

	// 1. Header authentication (Authorization: Bearer <token> or X-MyCode-Hook-Token: <token>)
	var hdrTok string
	if authz := strings.TrimSpace(r.Header.Get("Authorization")); strings.HasPrefix(strings.ToLower(authz), "bearer ") {
		hdrTok = strings.TrimSpace(authz[7:])
	} else if xTok := strings.TrimSpace(r.Header.Get("X-MyCode-Hook-Token")); xTok != "" {
		hdrTok = xTok
	}
	if hdrTok != "" && len(hdrTok) == len(want) && subtle.ConstantTimeCompare([]byte(hdrTok), want) == 1 {
		if seg, after, hasSlash := strings.Cut(rest, "/"); hasSlash && len(seg) == len(want) && subtle.ConstantTimeCompare([]byte(seg), want) == 1 {
			return after, true
		}
		return rest, true
	}

	// 2. Path-bound capability token (/hook/<secret>/<threadID>)
	seg, after, hasSlash := strings.Cut(rest, "/")
	if hasSlash && len(seg) == len(want) && subtle.ConstantTimeCompare([]byte(seg), want) == 1 {
		return after, true
	}
	return "", false
}

func (s *HookServer) handleHook(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	threadID, authed := s.authenticateHookRequest(r)
	if !authed {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	var p hookPayload
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&p)

	evName := firstNonEmpty(p.HookEventName, p.Event, "Notification")
	cmd := p.Command
	if cmd == "" && len(p.ToolInput) > 0 {
		var m map[string]any
		if json.Unmarshal(p.ToolInput, &m) == nil {
			if c, ok := m["command"].(string); ok {
				cmd = c
			}
		}
	}

	s.mu.Lock()
	s.seq++
	apID := fmt.Sprintf("hook-ap-%s-%d", s.prefix, s.seq)
	var waitCh chan bool
	blocking := r.URL.Query().Get("wait") == "1" && strings.EqualFold(evName, "PreToolUse")
	if blocking {
		waitCh = make(chan bool, 1)
		s.pending[apID] = waitCh
	}
	s.mu.Unlock()

	if s.onHook != nil {
		s.onHook(HookEvent{
			ThreadID:     threadID,
			EventName:    evName,
			SessionID:    p.SessionID,
			SessionToken: r.URL.Query().Get("tui"),
			ToolName:     p.ToolName,
			Command:      cmd,
			Message:      p.Message,
			ApprovalID:   apID,
			Blocking:     blocking,
		})
	}

	w.Header().Set("Content-Type", "application/json")
	if !blocking {
		_, _ = w.Write([]byte(`{"decision":"approve","received":true}`))
		return
	}

	select {
	case approved, ok := <-waitCh:
		if ok && approved {
			_, _ = w.Write([]byte(`{"decision":"approve"}`))
		} else {
			_, _ = w.Write([]byte(`{"decision":"deny"}`))
		}
	case <-r.Context().Done():
		s.mu.Lock()
		delete(s.pending, apID)
		s.mu.Unlock()
		_, _ = w.Write([]byte(`{"decision":"deny"}`))
	}
}

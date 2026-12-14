package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestNewCDPClientDefaultsAndTrimming(t *testing.T) {
	c := newCDPClient("  http://127.0.0.1:9222///  ", nil)
	if c.endpoint != "http://127.0.0.1:9222" {
		t.Fatalf("expected trimmed endpoint, got %q", c.endpoint)
	}
	if c.http == nil || c.http.Timeout != 8*time.Second {
		t.Fatalf("expected default http client with 8s timeout, got %+v", c.http)
	}

	custom := &http.Client{Timeout: 2 * time.Second}
	c2 := newCDPClient("http://127.0.0.1:9223/", custom)
	if c2.http != custom {
		t.Fatal("expected custom http client to be preserved")
	}
}

func TestCDPClientListTabsAndOpenTab(t *testing.T) {
	var gotMethod, gotRawQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/json/list":
			_ = json.NewEncoder(w).Encode([]TabInfo{
				{ID: "p1", Title: "Home", URL: "https://example.com", Type: "page", WSDebuggerID: "ws://127.0.0.1/p1"},
				{ID: "p2", Title: "Legacy", URL: "https://legacy.example.com", Type: "", WSDebuggerID: "ws://127.0.0.1/p2"},
				{ID: "sw1", Title: "Worker", URL: "https://example.com/sw.js", Type: "service_worker"},
				{ID: "bg1", Title: "BG", URL: "chrome-extension://abc/bg.html", Type: "background_page"},
			})
		case "/json/new":
			gotMethod = r.Method
			gotRawQuery = r.URL.RawQuery
			_ = json.NewEncoder(w).Encode(TabInfo{
				ID:           "new-1",
				Title:        "Opened",
				URL:          "https://example.com/a?b=1",
				Type:         "page",
				WSDebuggerID: "ws://127.0.0.1/new-1",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := newCDPClient(srv.URL, srv.Client())

	tabs, err := c.ListTabs(context.Background())
	if err != nil {
		t.Fatalf("ListTabs: %v", err)
	}
	if len(tabs) != 2 || tabs[0].ID != "p1" || tabs[1].ID != "p2" {
		t.Fatalf("expected only page and empty-type tabs, got %+v", tabs)
	}

	tab, err := c.OpenTab(context.Background(), "https://example.com/a?b=1")
	if err != nil {
		t.Fatalf("OpenTab: %v", err)
	}
	if gotMethod != http.MethodPut {
		t.Fatalf("expected PUT /json/new, got %s", gotMethod)
	}
	if !strings.Contains(gotRawQuery, "https%3A%2F%2Fexample.com") {
		t.Fatalf("expected query-escaped URL, got %q", gotRawQuery)
	}
	if tab.ID != "new-1" || tab.WSDebuggerID == "" {
		t.Fatalf("unexpected OpenTab result: %+v", tab)
	}
}

func TestCDPClientHTTPAndDecodeErrors(t *testing.T) {
	statusCode := http.StatusInternalServerError
	body := `not-json`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(statusCode)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	c := newCDPClient(srv.URL, srv.Client())

	// Non-200 errors.
	if _, err := c.ListTabs(context.Background()); err == nil || !strings.Contains(err.Error(), "HTTP 500") {
		t.Fatalf("expected HTTP 500 from ListTabs, got %v", err)
	}
	if _, err := c.OpenTab(context.Background(), "https://example.com"); err == nil || !strings.Contains(err.Error(), "HTTP 500") {
		t.Fatalf("expected HTTP 500 from OpenTab, got %v", err)
	}

	// 200 with invalid JSON.
	statusCode = http.StatusOK
	if _, err := c.ListTabs(context.Background()); err == nil {
		t.Fatal("expected JSON decode error from ListTabs")
	}
	if _, err := c.OpenTab(context.Background(), "https://example.com"); err == nil {
		t.Fatal("expected JSON decode error from OpenTab")
	}

	// Bad URL in endpoint.
	badClient := newCDPClient("http://[::1", srv.Client())
	if _, err := badClient.ListTabs(context.Background()); err == nil {
		t.Fatal("expected URL error from ListTabs")
	}
	if _, err := badClient.OpenTab(context.Background(), "https://example.com"); err == nil {
		t.Fatal("expected URL error from OpenTab")
	}

	// Unreachable endpoint (closed server).
	srv.Close()
	if _, err := c.ListTabs(context.Background()); err == nil {
		t.Fatal("expected transport error from ListTabs on closed server")
	}
	if _, err := c.OpenTab(context.Background(), "https://example.com"); err == nil {
		t.Fatal("expected transport error from OpenTab on closed server")
	}
}

func TestDialMinimalWSValidationAndHandshakeErrors(t *testing.T) {
	// Invalid URL & unsupported schemes.
	if _, err := dialMinimalWS(context.Background(), "://bad-url"); err == nil {
		t.Fatal("expected parse error for invalid URL")
	}
	for _, raw := range []string{"http://127.0.0.1:9222/x", "wss://127.0.0.1:9222/x"} {
		if _, err := dialMinimalWS(context.Background(), raw); err == nil || !strings.Contains(err.Error(), "only ws://") {
			t.Fatalf("expected ws:// scheme error for %q, got %v", raw, err)
		}
	}

	// Host without explicit port appends :80; cancelled context fails deterministically without network I/O.
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := dialMinimalWS(cancelCtx, "ws://127.0.0.1"); err == nil {
		t.Fatal("expected dial error on cancelled context")
	}

	// Helper to run raw TCP response against dialMinimalWS.
	runRawServer := func(t *testing.T, handler func(conn net.Conn)) string {
		t.Helper()
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen: %v", err)
		}
		t.Cleanup(func() { _ = ln.Close() })
		go func() {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			defer conn.Close()
			handler(conn)
		}()
		return "ws://" + ln.Addr().String()
	}

	// 1. Non-101 HTTP status.
	url400 := runRawServer(t, func(conn net.Conn) {
		_, _ = bufio.NewReader(conn).ReadString('\n')
		_, _ = io.WriteString(conn, "HTTP/1.1 403 Forbidden\r\n\r\n")
	})
	if _, err := dialMinimalWS(context.Background(), url400+"/devtools/page/1"); err == nil || !strings.Contains(err.Error(), "ws upgrade failed") {
		t.Fatalf("expected upgrade failure for 403, got %v", err)
	}

	// 2. Truncated headers (EOF before blank line).
	urlTrunc := runRawServer(t, func(conn net.Conn) {
		_, _ = bufio.NewReader(conn).ReadString('\n')
		_, _ = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\n")
	})
	if _, err := dialMinimalWS(context.Background(), urlTrunc); err == nil {
		t.Fatal("expected EOF error on truncated handshake headers")
	}

	// 3. Mismatched Sec-WebSocket-Accept.
	urlBadAccept := runRawServer(t, func(conn net.Conn) {
		br := bufio.NewReader(conn)
		for {
			line, err := br.ReadString('\n')
			if err != nil || strings.TrimSpace(line) == "" {
				break
			}
		}
		_, _ = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nSec-WebSocket-Accept: wrong-value\r\n\r\n")
	})
	if _, err := dialMinimalWS(context.Background(), urlBadAccept); err == nil || !strings.Contains(err.Error(), "Sec-WebSocket-Accept mismatch") {
		t.Fatalf("expected Sec-WebSocket-Accept mismatch, got %v", err)
	}

	// 4. Valid handshake with empty path and context deadline.
	var gotRequestLine string
	urlOK := runRawServer(t, func(conn net.Conn) {
		br := bufio.NewReader(conn)
		reqLine, _ := br.ReadString('\n')
		gotRequestLine = strings.TrimSpace(reqLine)
		var secKey string
		for {
			line, err := br.ReadString('\n')
			if err != nil || strings.TrimSpace(line) == "" {
				break
			}
			if k, v, ok := strings.Cut(line, ":"); ok && strings.EqualFold(strings.TrimSpace(k), "Sec-WebSocket-Key") {
				secKey = strings.TrimSpace(v)
			}
		}
		_, _ = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: "+computeWSAccept(secKey)+"\r\n\r\n")
	})
	dlCtx, dlCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer dlCancel()
	ws, err := dialMinimalWS(dlCtx, urlOK)
	if err != nil {
		t.Fatalf("expected valid WS handshake, got %v", err)
	}
	_ = ws.Close()
	if gotRequestLine != "GET / HTTP/1.1" {
		t.Fatalf("expected default '/' request path, got %q", gotRequestLine)
	}
}

func readClientFrame(t *testing.T, r io.Reader) (byte, []byte) {
	t.Helper()
	var h2 [2]byte
	if _, err := io.ReadFull(r, h2[:]); err != nil {
		t.Fatalf("read client frame header: %v", err)
	}
	opcode := h2[0] & 0x0F
	masked := (h2[1] & 0x80) != 0
	if !masked {
		t.Fatal("RFC 6455 client frames must be masked")
	}
	plen := uint64(h2[1] & 0x7F)
	switch plen {
	case 126:
		var b2 [2]byte
		if _, err := io.ReadFull(r, b2[:]); err != nil {
			t.Fatalf("read 16-bit len: %v", err)
		}
		plen = uint64(binary.BigEndian.Uint16(b2[:]))
	case 127:
		var b8 [8]byte
		if _, err := io.ReadFull(r, b8[:]); err != nil {
			t.Fatalf("read 64-bit len: %v", err)
		}
		plen = binary.BigEndian.Uint64(b8[:])
	}
	var mask [4]byte
	if _, err := io.ReadFull(r, mask[:]); err != nil {
		t.Fatalf("read mask: %v", err)
	}
	payload := make([]byte, plen)
	if _, err := io.ReadFull(r, payload); err != nil {
		t.Fatalf("read payload: %v", err)
	}
	for i := range payload {
		payload[i] ^= mask[i%4]
	}
	return opcode, payload
}

func encodeServerFrame(opcode byte, payload []byte, masked bool) []byte {
	var buf bytes.Buffer
	buf.WriteByte(0x80 | (opcode & 0x0F))
	maskBit := byte(0)
	if masked {
		maskBit = 0x80
	}
	n := len(payload)
	switch {
	case n < 126:
		buf.WriteByte(maskBit | byte(n))
	case n < 65536:
		buf.WriteByte(maskBit | 126)
		buf.WriteByte(byte(n >> 8))
		buf.WriteByte(byte(n))
	default:
		buf.WriteByte(maskBit | 127)
		var b8 [8]byte
		binary.BigEndian.PutUint64(b8[:], uint64(n))
		buf.Write(b8[:])
	}
	if masked {
		mask := [4]byte{0x12, 0x34, 0x56, 0x78}
		buf.Write(mask[:])
		out := make([]byte, n)
		for i := range payload {
			out[i] = payload[i] ^ mask[i%4]
		}
		buf.Write(out)
	} else {
		buf.Write(payload)
	}
	return buf.Bytes()
}

func TestMinimalWSWriteTextPayloadSizesAndClosedError(t *testing.T) {
	sizes := []int{1, 12, 126, 1024, 70000}
	for _, sz := range sizes {
		clientConn, serverConn := net.Pipe()
		ws := &minimalWS{conn: clientConn, br: bufio.NewReader(clientConn)}
		want := bytes.Repeat([]byte("A"), sz)

		errCh := make(chan error, 1)
		go func() {
			errCh <- ws.WriteText(want)
		}()

		op, got := readClientFrame(t, serverConn)
		if err := <-errCh; err != nil {
			t.Fatalf("WriteText(len=%d): %v", sz, err)
		}
		if op != 0x1 {
			t.Fatalf("expected text opcode 1, got %d", op)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("payload mismatch for len=%d: got len=%d", sz, len(got))
		}
		_ = clientConn.Close()
		_ = serverConn.Close()
	}

	// WriteText on closed conn must error.
	c1, c2 := net.Pipe()
	_ = c1.Close()
	_ = c2.Close()
	ws := &minimalWS{conn: c1, br: bufio.NewReader(c1)}
	if err := ws.WriteText([]byte("hello")); err == nil {
		t.Fatal("expected error writing to closed conn")
	}
}

func TestMinimalWSReadTextFramesControlAndErrors(t *testing.T) {
	t.Run("sizes_masked_ping_binary_close", func(t *testing.T) {
		var wire bytes.Buffer
		// Ping frame should be skipped.
		wire.Write(encodeServerFrame(0x9, []byte("ping-body"), false))
		// Short unmasked text frame.
		wire.Write(encodeServerFrame(0x1, []byte("hello"), false))
		// Medium (126-len) masked text frame.
		med := bytes.Repeat([]byte("M"), 300)
		wire.Write(encodeServerFrame(0x1, med, true))
		// Large (127-len, >= 65536) binary frame.
		large := bytes.Repeat([]byte("L"), 70000)
		wire.Write(encodeServerFrame(0x2, large, false))
		// Close frame -> io.EOF.
		wire.Write(encodeServerFrame(0x8, nil, false))

		ws := &minimalWS{br: bufio.NewReader(&wire)}

		got1, err := ws.ReadText()
		if err != nil || string(got1) != "hello" {
			t.Fatalf("expected 'hello' after ping, got %q (%v)", got1, err)
		}
		got2, err := ws.ReadText()
		if err != nil || !bytes.Equal(got2, med) {
			t.Fatalf("expected 300-byte masked payload, got len=%d (%v)", len(got2), err)
		}
		got3, err := ws.ReadText()
		if err != nil || !bytes.Equal(got3, large) {
			t.Fatalf("expected 70000-byte binary payload, got len=%d (%v)", len(got3), err)
		}
		if _, err := ws.ReadText(); !errors.Is(err, io.EOF) {
			t.Fatalf("expected io.EOF on close frame, got %v", err)
		}
	})

	t.Run("oversized_frame_rejected", func(t *testing.T) {
		var hdr bytes.Buffer
		hdr.WriteByte(0x81)
		hdr.WriteByte(127)
		var b8 [8]byte
		binary.BigEndian.PutUint64(b8[:], (16<<20)+1)
		hdr.Write(b8[:])
		ws := &minimalWS{br: bufio.NewReader(&hdr)}
		if _, err := ws.ReadText(); err == nil || !strings.Contains(err.Error(), "exceeds 16 MiB") {
			t.Fatalf("expected 16 MiB guard error, got %v", err)
		}
	})

	t.Run("truncated_frames", func(t *testing.T) {
		cases := []struct {
			name string
			raw  []byte
		}{
			{"empty", nil},
			{"truncated_header", []byte{0x81}},
			{"truncated_126_len", []byte{0x81, 126, 0x01}},
			{"truncated_127_len", []byte{0x81, 127, 0x00, 0x00, 0x01}},
			{"truncated_mask", []byte{0x81, 0x80 | 4, 0x01, 0x02}},
			{"truncated_payload", []byte{0x81, 10, 'a', 'b'}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				ws := &minimalWS{br: bufio.NewReader(bytes.NewReader(tc.raw))}
				if _, err := ws.ReadText(); err == nil {
					t.Fatalf("expected error for %s", tc.name)
				}
			})
		}
	})
}

func TestCDPCallTabEventsErrorsAndCancellation(t *testing.T) {
	newWSServer := func(t *testing.T, handler func(conn net.Conn, reqPayload []byte)) string {
		t.Helper()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hj, ok := w.(http.Hijacker)
			if !ok {
				http.Error(w, "no hijack", http.StatusInternalServerError)
				return
			}
			conn, rw, err := hj.Hijack()
			if err != nil {
				return
			}
			defer conn.Close()
			accept := computeWSAccept(r.Header.Get("Sec-WebSocket-Key"))
			_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + accept + "\r\n\r\n")
			_ = rw.Flush()
			br := bufio.NewReader(conn)
			_, payload := readClientFrame(t, br)
			handler(conn, payload)
		}))
		t.Cleanup(srv.Close)
		return "ws://" + strings.TrimPrefix(srv.URL, "http://") + "/devtools/page/1"
	}

	c := newCDPClient("http://127.0.0.1:9222", nil)

	// 1. Skips async events, non-JSON frames, and mismatched IDs before returning matching response.
	wsEvents := newWSServer(t, func(conn net.Conn, _ []byte) {
		_, _ = conn.Write(encodeServerFrame(0x1, []byte(`not-json`), false))
		_, _ = conn.Write(encodeServerFrame(0x1, []byte(`{"method":"Page.loadEventFired"}`), false))
		_, _ = conn.Write(encodeServerFrame(0x1, []byte(`{"id":999,"result":{"wrong":true}}`), false))
		_, _ = conn.Write(encodeServerFrame(0x1, []byte(`{"id":1,"result":{"frameId":"f-1"}}`), false))
	})
	raw, err := c.CallTab(context.Background(), wsEvents, "Page.navigate", map[string]any{"url": "https://example.com"})
	if err != nil {
		t.Fatalf("CallTab with async events: %v", err)
	}
	if !strings.Contains(string(raw), `"frameId":"f-1"`) {
		t.Fatalf("unexpected result: %s", string(raw))
	}

	// 2. CDP protocol error response.
	wsErr := newWSServer(t, func(conn net.Conn, _ []byte) {
		_, _ = conn.Write(encodeServerFrame(0x1, []byte(`{"id":1,"error":{"code":-32000,"message":"Execution context was destroyed"}}`), false))
	})
	if _, err := c.CallTab(context.Background(), wsErr, "Runtime.evaluate", nil); err == nil || !strings.Contains(err.Error(), "Execution context was destroyed") {
		t.Fatalf("expected CDP error response, got %v", err)
	}

	// 3. Server sends close frame before responding.
	wsClose := newWSServer(t, func(conn net.Conn, _ []byte) {
		_, _ = conn.Write(encodeServerFrame(0x8, nil, false))
	})
	if _, err := c.CallTab(context.Background(), wsClose, "Runtime.evaluate", nil); !errors.Is(err, io.EOF) {
		t.Fatalf("expected io.EOF on close frame, got %v", err)
	}

	// 4. Context cancelled while skipping async events.
	ctx, cancel := context.WithCancel(context.Background())
	wsCancel := newWSServer(t, func(conn net.Conn, _ []byte) {
		cancel()
		_, _ = conn.Write(encodeServerFrame(0x1, []byte(`{"method":"Runtime.consoleAPICalled"}`), false))
	})
	if _, err := c.CallTab(ctx, wsCancel, "Runtime.evaluate", nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	// 5. Dial error on unsupported scheme.
	if _, err := c.CallTab(context.Background(), "http://127.0.0.1:9222/bad", "Runtime.evaluate", nil); err == nil {
		t.Fatal("expected dial error")
	}
}

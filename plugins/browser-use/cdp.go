package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

// TabInfo represents one open browser tab discovered via CDP or Extension Bridge.
type TabInfo struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	URL          string `json:"url"`
	Type         string `json:"type,omitempty"`
	WSDebuggerID string `json:"webSocketDebuggerUrl,omitempty"`
}

// SnapshotElement is one numbered interactive DOM element returned by browser.snapshot.
type SnapshotElement struct {
	Index int    `json:"index"`
	Tag   string `json:"tag"`
	Role  string `json:"role,omitempty"`
	Text  string `json:"text,omitempty"`
	Href  string `json:"href,omitempty"`
	Input string `json:"input_type,omitempty"`
}

// PageSnapshot is the structured accessibility/DOM summary returned to agents.
type PageSnapshot struct {
	URL      string            `json:"url"`
	Title    string            `json:"title"`
	Elements []SnapshotElement `json:"elements"`
	Text     string            `json:"text,omitempty"`
}

// cdpClient talks HTTP + pure-Go RFC 6455 WebSocket to a Chromium DevTools endpoint.
type cdpClient struct {
	endpoint string
	http     *http.Client
}

func newCDPClient(endpoint string, hc *http.Client) *cdpClient {
	if hc == nil {
		hc = &http.Client{Timeout: 8 * time.Second}
	}
	return &cdpClient{
		endpoint: strings.TrimRight(strings.TrimSpace(endpoint), "/"),
		http:     hc,
	}
}

func (c *cdpClient) ListTabs(ctx context.Context) ([]TabInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpoint+"/json/list", nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("cdp /json/list HTTP %d", resp.StatusCode)
	}
	var all []TabInfo
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&all); err != nil {
		return nil, err
	}
	out := make([]TabInfo, 0, len(all))
	for _, t := range all {
		if t.Type == "" || t.Type == "page" {
			out = append(out, t)
		}
	}
	return out, nil
}

func (c *cdpClient) OpenTab(ctx context.Context, targetURL string) (TabInfo, error) {
	u := c.endpoint + "/json/new?" + url.QueryEscape(targetURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, u, nil)
	if err != nil {
		return TabInfo{}, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return TabInfo{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return TabInfo{}, fmt.Errorf("cdp /json/new HTTP %d", resp.StatusCode)
	}
	var tab TabInfo
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&tab); err != nil {
		return TabInfo{}, err
	}
	return tab, nil
}

func (c *cdpClient) CallTab(ctx context.Context, wsURL, method string, params map[string]any) (json.RawMessage, error) {
	ws, err := dialMinimalWS(ctx, wsURL)
	if err != nil {
		return nil, err
	}
	defer ws.Close()

	reqID := int64(1)
	payload, err := json.Marshal(map[string]any{
		"id":     reqID,
		"method": method,
		"params": params,
	})
	if err != nil {
		return nil, err
	}
	if err := ws.WriteText(payload); err != nil {
		return nil, err
	}

	for {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		frame, err := ws.ReadText()
		if err != nil {
			return nil, err
		}
		var msg struct {
			ID     int64           `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(frame, &msg) != nil || msg.ID != reqID {
			continue // skip asynchronous CDP event notifications
		}
		if msg.Error != nil {
			return nil, fmt.Errorf("cdp %s error %d: %s", method, msg.Error.Code, msg.Error.Message)
		}
		return msg.Result, nil
	}
}

// minimalWS implements RFC 6455 client framing over stdlib net.Conn with zero external deps.
type minimalWS struct {
	conn net.Conn
	br   *bufio.Reader
	wmu  sync.Mutex
}

func dialMinimalWS(ctx context.Context, rawURL string) (*minimalWS, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, err
	}
	if u.Scheme != "ws" {
		return nil, fmt.Errorf("only ws:// loopback CDP endpoints supported, got %q", u.Scheme)
	}
	host := u.Host
	if !strings.Contains(host, ":") {
		host += ":80"
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", host)
	if err != nil {
		return nil, err
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}

	var keyRaw [16]byte
	_, _ = rand.Read(keyRaw[:])
	secKey := base64.StdEncoding.EncodeToString(keyRaw[:])

	path := u.RequestURI()
	if path == "" {
		path = "/"
	}
	req := fmt.Sprintf("GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n",
		path, u.Host, secKey)
	if _, err := io.WriteString(conn, req); err != nil {
		_ = conn.Close()
		return nil, err
	}

	br := bufio.NewReader(conn)
	statusLine, err := br.ReadString('\n')
	if err != nil || !strings.Contains(statusLine, "101") {
		_ = conn.Close()
		return nil, fmt.Errorf("ws upgrade failed: %q (%v)", strings.TrimSpace(statusLine), err)
	}
	expectedAccept := computeWSAccept(secKey)
	gotAccept := ""
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			_ = conn.Close()
			return nil, err
		}
		line = strings.TrimSpace(line)
		if line == "" {
			break
		}
		if k, v, ok := strings.Cut(line, ":"); ok && strings.EqualFold(strings.TrimSpace(k), "Sec-WebSocket-Accept") {
			gotAccept = strings.TrimSpace(v)
		}
	}
	if gotAccept != expectedAccept {
		_ = conn.Close()
		return nil, errors.New("ws Sec-WebSocket-Accept mismatch")
	}
	return &minimalWS{conn: conn, br: br}, nil
}

func computeWSAccept(key string) string {
	h := sha1.New()
	_, _ = io.WriteString(h, key+wsGUID)
	return base64.StdEncoding.EncodeToString(h.Sum(nil))
}

func (w *minimalWS) Close() error { return w.conn.Close() }

func (w *minimalWS) WriteText(payload []byte) error {
	w.wmu.Lock()
	defer w.wmu.Unlock()

	var hdr []byte
	hdr = append(hdr, 0x81) // FIN=1, opcode=1 (text)
	n := len(payload)
	switch {
	case n < 126:
		hdr = append(hdr, 0x80|byte(n)) // MASK=1
	case n < 65536:
		hdr = append(hdr, 0x80|126, byte(n>>8), byte(n))
	default:
		hdr = append(hdr, 0x80|127)
		var b8 [8]byte
		binary.BigEndian.PutUint64(b8[:], uint64(n))
		hdr = append(hdr, b8[:]...)
	}
	var mask [4]byte
	_, _ = rand.Read(mask[:])
	hdr = append(hdr, mask[:]...)

	masked := make([]byte, n)
	for i := 0; i < n; i++ {
		masked[i] = payload[i] ^ mask[i%4]
	}
	if _, err := w.conn.Write(hdr); err != nil {
		return err
	}
	_, err := w.conn.Write(masked)
	return err
}

func (w *minimalWS) ReadText() ([]byte, error) {
	for {
		var h2 [2]byte
		if _, err := io.ReadFull(w.br, h2[:]); err != nil {
			return nil, err
		}
		opcode := h2[0] & 0x0F
		masked := (h2[1] & 0x80) != 0
		plen := uint64(h2[1] & 0x7F)
		switch plen {
		case 126:
			var b2 [2]byte
			if _, err := io.ReadFull(w.br, b2[:]); err != nil {
				return nil, err
			}
			plen = uint64(binary.BigEndian.Uint16(b2[:]))
		case 127:
			var b8 [8]byte
			if _, err := io.ReadFull(w.br, b8[:]); err != nil {
				return nil, err
			}
			plen = binary.BigEndian.Uint64(b8[:])
		}
		if plen > 16<<20 {
			return nil, errors.New("ws frame exceeds 16 MiB")
		}
		var mask [4]byte
		if masked {
			if _, err := io.ReadFull(w.br, mask[:]); err != nil {
				return nil, err
			}
		}
		data := make([]byte, plen)
		if _, err := io.ReadFull(w.br, data); err != nil {
			return nil, err
		}
		if masked {
			for i := range data {
				data[i] ^= mask[i%4]
			}
		}
		switch opcode {
		case 0x8:
			return nil, io.EOF
		case 0x9: // Ping -> ignore/continue
			continue
		case 0x1, 0x2:
			return data, nil
		}
	}
}

const numberedSnapshotJS = `(() => {
  const els = Array.from(document.querySelectorAll('a,button,input,textarea,select,[role="button"],[role="link"]')).slice(0, 120);
  const items = [];
  els.forEach((el, idx) => {
    const n = idx + 1;
    el.setAttribute('data-mycode-idx', String(n));
    items.push({
      index: n,
      tag: el.tagName.toLowerCase(),
      role: el.getAttribute('role') || '',
      text: (el.innerText || el.value || el.getAttribute('aria-label') || '').trim().slice(0, 120),
      href: el.getAttribute('href') || '',
      input_type: el.getAttribute('type') || ''
    });
  });
  return JSON.stringify({ url: location.href, title: document.title, elements: items, text: (document.body ? document.body.innerText : '').slice(0, 4000) });
})()`

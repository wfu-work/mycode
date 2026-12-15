package relayclient

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// LoopbackOAuthConfig configures a /connect/mycode browser loopback OAuth flow.
type LoopbackOAuthConfig struct {
	RelayURL    string
	HostID      string
	HostName    string
	Kind        string
	Version     string
	OpenBrowser func(authURL string) error
	Timeout     time.Duration
}

// LoopbackOAuthSession represents a running local loopback listener waiting for
// /connect/mycode browser authorization.
type LoopbackOAuthSession struct {
	AuthURL     string
	CallbackURL string
	State       string

	ln     net.Listener
	srv    *http.Server
	codeCh chan string
	errCh  chan error
	once   sync.Once
}

// StartLoopbackOAuth binds an ephemeral 127.0.0.1:0 callback listener, builds
// the <relayURL>/connect/mycode authorization URL, and optionally invokes
// cfg.OpenBrowser. Call Wait to block for the callback and exchange the code.
func StartLoopbackOAuth(cfg LoopbackOAuthConfig) (*LoopbackOAuthSession, error) {
	base, err := NormalizeBaseURL(cfg.RelayURL)
	if err != nil {
		return nil, err
	}
	stateBuf := make([]byte, 16)
	if _, err := rand.Read(stateBuf); err != nil {
		return nil, fmt.Errorf("generate oauth state: %w", err)
	}
	state := hex.EncodeToString(stateBuf)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("bind loopback oauth listener: %w", err)
	}
	cbURL := "http://" + ln.Addr().String() + "/callback"

	q := url.Values{}
	q.Set("callback", cbURL)
	q.Set("state", state)
	if hn := strings.TrimSpace(cfg.HostName); hn != "" {
		q.Set("host_name", hn)
	}
	authURL := base + "/connect/mycode?" + q.Encode()

	sess := &LoopbackOAuthSession{
		AuthURL:     authURL,
		CallbackURL: cbURL,
		State:       state,
		ln:          ln,
		codeCh:      make(chan string, 1),
		errCh:       make(chan error, 1),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/callback", func(w http.ResponseWriter, r *http.Request) {
		gotState := strings.TrimSpace(r.URL.Query().Get("state"))
		if subtle.ConstantTimeCompare([]byte(gotState), []byte(state)) != 1 {
			http.Error(w, "invalid oauth state", http.StatusBadRequest)
			return
		}
		code := strings.TrimSpace(r.URL.Query().Get("code"))
		if code == "" {
			http.Error(w, "missing authorization code", http.StatusBadRequest)
			return
		}
		select {
		case sess.codeCh <- code:
		default:
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!doctype html><html><body style="font-family:system-ui,-apple-system,sans-serif;padding:40px;text-align:center"><h2>Authorization Complete</h2><p>You can close this tab and return to MyCode.</p></body></html>`))
	})
	sess.srv = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		if err := sess.srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			select {
			case sess.errCh <- err:
			default:
			}
		}
	}()

	if cfg.OpenBrowser != nil {
		if err := cfg.OpenBrowser(authURL); err != nil {
			sess.Close()
			return nil, fmt.Errorf("open browser for oauth: %w", err)
		}
	}
	return sess, nil
}

// Wait blocks until the browser redirects back to the loopback callback, then
// exchanges the single-use OAuth code for permanent relay host credentials.
func (s *LoopbackOAuthSession) Wait(ctx context.Context, cfg LoopbackOAuthConfig) (*PairResult, error) {
	defer s.Close()
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var code string
	select {
	case <-waitCtx.Done():
		return nil, waitCtx.Err()
	case err := <-s.errCh:
		return nil, err
	case code = <-s.codeCh:
	}

	exCtx, exCancel := context.WithTimeout(ctx, 15*time.Second)
	defer exCancel()
	return ExchangeOAuthCode(exCtx, cfg.RelayURL, code, cfg.HostID, cfg.HostName, cfg.Kind, cfg.Version)
}

// Close shuts down the temporary loopback callback server.
func (s *LoopbackOAuthSession) Close() {
	s.once.Do(func() {
		if s.srv != nil {
			shutCtx, cancel := context.WithTimeout(context.Background(), time.Second)
			_ = s.srv.Shutdown(shutCtx)
			cancel()
		}
		if s.ln != nil {
			_ = s.ln.Close()
		}
	})
}

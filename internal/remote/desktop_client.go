package remote

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"mycode/internal/agent"
)

var (
	errDesktopProtocol          = errors.New("incompatible MyCode background service protocol")
	ErrDesktopRunMissing        = errors.New("background agent run is no longer available")
	ErrDesktopStartUnknown      = errors.New("background agent start was not confirmed")
	ErrDesktopActionUnavailable = errors.New("background agent action is no longer available")
)

// DesktopClient connects the native UI to the local background agent service.
type DesktopClient struct {
	root       string
	executable string
	http       *http.Client

	launchMu sync.Mutex
}

// NewDesktopClient uses a private Unix socket separate from mobile sync.
func NewDesktopClient(prefsPath, executable string) *DesktopClient {
	root := filepath.Join(filepath.Dir(prefsPath), "background")
	socket := filepath.Join(root, "mycode.sock")
	dialer := &net.Dialer{Timeout: time.Second}
	return &DesktopClient{
		root: root, executable: executable,
		http: &http.Client{
			Transport: &http.Transport{
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					return dialer.DialContext(ctx, "unix", socket)
				},
				ResponseHeaderTimeout: 12 * time.Second,
			},
		},
	}
}

// NewDesktopRunID identifies a start request across app and service restarts.
func NewDesktopRunID() string {
	var id [16]byte
	rand.Read(id[:])
	return hex.EncodeToString(id[:])
}

// ReloadPlugins asks a running background agent service (if any) to reload
// its shared plugins.db state without restarting active agent turns.
func (c *DesktopClient) ReloadPlugins(ctx context.Context) error {
	if c == nil {
		return nil
	}
	if err := c.ping(ctx); err != nil {
		return nil
	}
	resp, err := c.request(ctx, http.MethodPost, "/plugins/reload", nil)
	return checkDesktopResponse(resp, err)
}

func (c *DesktopClient) Start(ctx context.Context, id string, req DesktopRunRequest) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := c.ensure(ctx); err != nil {
		return err
	}
	// Inherit this desktop's CLI configuration (preserving custom proxy or
	// caller-supplied env overrides) without storing credentials in the
	// LaunchAgent plist or the replay journal.
	req.Environment = resolveDesktopRunEnv(req)
	response, err := c.request(ctx, http.MethodPut, "/runs/"+id, req)
	if err != nil {
		// Resending is safe even if the service received the first request.
		response, err = c.request(ctx, http.MethodPut, "/runs/"+id, req)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrDesktopStartUnknown, err)
		}
	}
	return checkDesktopResponse(response, err)
}

func resolveDesktopRunEnv(req DesktopRunRequest) []string {
	var env []string
	switch {
	case len(req.Environment) > 0:
		env = slices.Clone(req.Environment)
	case len(req.RunRequest.Environment) > 0:
		env = slices.Clone(req.RunRequest.Environment)
	default:
		env = os.Environ()
	}
	if req.SessionCacheGeneration != "" {
		// Earlier helpers already include the incoming environment in their ACP
		// cache signature, so a helper surviving an update sees the switch too.
		env = append(env, "MYCODE_SESSION_CACHE_GENERATION="+req.SessionCacheGeneration)
	}
	return env
}

// Watch resumes the same stream at the next event after a broken connection.
// Its cancellation only stops the reader. Action is the sole way to stop a run.
func (c *DesktopClient) Watch(ctx context.Context, id string, emit func(DesktopEvent)) error {
	var offset int64
	for ctx.Err() == nil {
		ensureCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		err := c.ensure(ensureCtx)
		cancel()
		if err == nil {
			response, err := c.request(ctx, http.MethodGet, "/runs/"+id+"/events?after="+strconv.FormatInt(offset, 10), nil)
			if err == nil && response.StatusCode == http.StatusOK {
				dec := json.NewDecoder(response.Body)
				for {
					var ev DesktopEvent
					if err := dec.Decode(&ev); err != nil {
						break
					}
					offset++
					emit(ev)
					if ev.Agent != nil && ev.Agent.Kind == agent.EventDone {
						response.Body.Close()
						return nil
					}
				}
				response.Body.Close()
			} else if errors.Is(checkDesktopResponse(response, err), ErrDesktopRunMissing) {
				return ErrDesktopRunMissing
			}
		}
		timer := time.NewTimer(time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return ctx.Err()
}

func (c *DesktopClient) Action(ctx context.Context, id string, action DesktopAction) error {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	response, err := c.request(ctx, http.MethodPost, "/runs/"+id+"/action", action)
	if err == nil && response.StatusCode == http.StatusConflict {
		response.Body.Close()
		return ErrDesktopActionUnavailable
	}
	return checkDesktopResponse(response, err)
}

func (c *DesktopClient) Acknowledge(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	response, err := c.request(ctx, http.MethodDelete, "/runs/"+id, nil)
	_ = checkDesktopResponse(response, err)
}

func (c *DesktopClient) CloseThread(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	response, err := c.request(ctx, http.MethodDelete, "/threads/"+url.PathEscape(id), nil)
	_ = checkDesktopResponse(response, err)
}

func (c *DesktopClient) request(ctx context.Context, method, path string, body any) (*http.Response, error) {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://mycode-background"+path, reader)
	if err != nil {
		return nil, err
	}
	response, err := c.http.Do(req)
	if err == nil && response.Header.Get(desktopProtocolHeader) != desktopProtocolVersion {
		response.Body.Close()
		return nil, errDesktopProtocol
	}
	return response, err
}

func checkDesktopResponse(resp *http.Response, err error) error {
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	if resp.StatusCode == http.StatusNotFound {
		return ErrDesktopRunMissing
	}
	message, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return fmt.Errorf("background agent service: %s", strings.TrimSpace(string(message)))
}

func (c *DesktopClient) ping(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 750*time.Millisecond)
	defer cancel()
	response, err := c.request(ctx, http.MethodGet, "/health", nil)
	return checkDesktopResponse(response, err)
}

func (c *DesktopClient) ensure(ctx context.Context) error {
	if err := c.ping(ctx); err == nil || errors.Is(err, errDesktopProtocol) {
		return err
	}
	c.launchMu.Lock()
	defer c.launchMu.Unlock()
	if err := c.ping(ctx); err == nil || errors.Is(err, errDesktopProtocol) {
		return err
	}
	if err := c.launch(ctx); err != nil {
		return err
	}
	waitTimer := time.NewTimer(100 * time.Millisecond)
	defer waitTimer.Stop()
	for {
		if c.ping(ctx) == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for MyCode background service: %w", ctx.Err())
		case <-waitTimer.C:
			waitTimer.Reset(100 * time.Millisecond)
		}
	}
}

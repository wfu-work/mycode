// Package mobilepush binds one authenticated MyCode pairing to one MyPush
// installation. Callers own authentication and the encrypted center settings.
package mobilepush

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wfu-work/mypush-sdk/go/mypush"
)

const Prefix = "/api/v1/devices/mypush/"
const (
	Challenge = "mycode.binding.challenge"
	Test      = "mycode.test"
)

type Config struct {
	ServerURL string `json:"server_url"`
	AppID     string `json:"app_id"`
	ClientKey string `json:"client_key"`
	Secret    string `json:"-"`
}

func (c Config) Valid() bool {
	u, err := url.Parse(c.ServerURL)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.ContainsAny(c.ServerURL, "#\\") {
		return false
	}
	loop := u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback()
	return (u.Scheme == "https" || u.Scheme == "http" && loop) && strings.HasPrefix(c.AppID, "app_") && strings.HasPrefix(c.ClientKey, "mpc_") && strings.HasPrefix(c.Secret, "mps_")
}

func (c Config) centerID() string {
	sum := sha256.Sum256([]byte(c.ServerURL + "\x00" + c.AppID + "\x00" + c.ClientKey))
	return hex.EncodeToString(sum[:])
}

type Binding struct {
	Preferences Preferences `json:"preferences,omitzero"`
	Since       int64       `json:"since,omitempty"`
	ID          string      `json:"binding_id"`
	Device      string      `json:"device_id"`
	Center      string      `json:"center_id"`
}

type pending struct {
	Binding
	nonce   string
	expires time.Time
}

type receipt struct {
	Binding
	messageID string
	expires   time.Time
}

type Service struct {
	detached   bool
	mu         sync.Mutex
	path       string
	config     Config
	client     *mypush.Client
	paused     Failure
	bindings   map[string]Binding
	challenges map[string]pending
	tests      map[string]receipt
	next       map[string]time.Time
	now        func() time.Time
}

func Open(path string) (*Service, error) {
	s := &Service{path: path, bindings: map[string]Binding{}, challenges: map[string]pending{}, tests: map[string]receipt{}, next: map[string]time.Time{}, now: time.Now}
	if path != "" {
		raw, err := os.ReadFile(path)
		if err == nil {
			if json.Unmarshal(raw, &s.bindings) != nil || s.bindings == nil {
				return nil, errors.New("invalid MyPush bindings")
			}
		} else if !os.IsNotExist(err) {
			return nil, err
		}
	}
	return s, nil
}

// EnableDetached is set only by the desktop gateway before serving requests.
func (s *Service) EnableDetached() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.detached = true
}

// RefreshDetached is for the read-only background sender. Keep its pause and
// transport state until the center changes. Only the gateway owns mutations.
func (s *Service) RefreshDetached() (bool, error) {
	next, err := Open(s.path)
	if err != nil {
		return false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bindings = next.bindings
	for _, b := range s.bindings {
		if b.Since > 0 && b.Preferences.Detached {
			return true, nil
		}
	}
	return false, nil
}

// Configure accepts only host-owned settings. A change of center never reuses
// a verification made against a different inbox.
func (s *Service) Configure(cfg Config) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cfg == s.config {
		return
	}
	clear(s.challenges)
	clear(s.tests)
	s.config = cfg
	s.paused = ""
	s.client = nil
	if cfg.Valid() {
		hc := &http.Client{Timeout: 6 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		s.client = mypush.NewClient(cfg.ServerURL, cfg.AppID, cfg.Secret, mypush.WithHTTPClient(hc), mypush.WithMaxRetries(0))
	}
}

func (s *Service) save(next map[string]Binding) error {
	if s.path != "" {
		data, err := json.Marshal(next)
		if err != nil {
			return err
		}
		if err = os.MkdirAll(filepath.Dir(s.path), 0700); err != nil {
			return err
		}
		f, err := os.CreateTemp(filepath.Dir(s.path), ".mypush-*")
		if err != nil {
			return err
		}
		defer os.Remove(f.Name())
		_, err = f.Write(data)
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return err
		}
		if err = os.Rename(f.Name(), s.path); err != nil {
			return err
		}
	}
	s.bindings = next
	return nil
}

func (s *Service) Forget(pair string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.challenges, pair)
	delete(s.tests, pair)
	if _, exists := s.bindings[pair]; !exists {
		return nil
	}
	next := maps.Clone(s.bindings)
	delete(next, pair)
	return s.save(next)
}

func validDevice(id string) bool {
	return len(id) > 4 && len(id) <= 128 && strings.HasPrefix(id, "dev_") && strings.TrimSpace(id) == id && !strings.ContainsAny(id, " \r\n\t,")
}
func (s *Service) active(pair string) Binding {
	b := s.bindings[pair]
	if s.client == nil || b.Center != s.config.centerID() || !validDevice(b.Device) {
		return Binding{}
	}
	return b
}
func (s *Service) Bound(pair string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.active(pair).ID != ""
}

func token() string {
	var b [24]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

type Failure string

func (f Failure) Error() string { return string(f) }

const (
	Off         Failure = "disabled"
	Invalid     Failure = "invalid_request"
	Unbound     Failure = "not_bound"
	Expired     Failure = "challenge_invalid"
	Limited     Failure = "rate_limited"
	Unmatched   Failure = "target_mismatch"
	Unavailable Failure = "center_unavailable"
	Storage     Failure = "binding_storage"
)

func (s *Service) limit(key string) bool {
	now := s.now()
	maps.DeleteFunc(s.challenges, func(_ string, p pending) bool { return !p.expires.After(now) })
	maps.DeleteFunc(s.tests, func(_ string, r receipt) bool { return !r.expires.After(now) })
	maps.DeleteFunc(s.next, func(_ string, t time.Time) bool { return !t.After(now) })
	if now.Before(s.next[key]) {
		return false
	}
	s.next[key] = now.Add(5 * time.Second)
	return true
}

// Never use an empty Target: the center treats it as an application broadcast.
func send(ctx context.Context, client *mypush.Client, b Binding, kind string, nonce string, expires time.Time, now time.Time) (string, error) {
	if client == nil || b.ID == "" || !validDevice(b.Device) {
		return "", Unbound
	}
	ttl := int(expires.Sub(now) / time.Second)
	if ttl < 1 {
		return "", Expired
	}
	data := map[string]string{"v": "1", "binding_id": b.ID, "expires_at": strconv.FormatInt(expires.Unix(), 10)}
	if kind == Challenge {
		data["nonce"] = nonce
	}
	resp, err := client.Push(ctx, mypush.PushRequest{
		EventID: b.ID + "." + token(), EventType: kind, Target: mypush.Target{DeviceIDs: []string{b.Device}},
		Title: "MyCode", Body: "MyPush", Priority: mypush.PriorityNormal, TTLSec: ttl, Data: data,
	})
	if err != nil {
		return "", Unavailable
	}
	if resp.MatchedCount != 1 || resp.MsgID == "" || resp.WebhookCount != 0 {
		return "", Unmatched
	}
	return resp.MsgID, nil
}

func (s *Service) begin(ctx context.Context, pair, device string) (Binding, error) {
	if !validDevice(device) {
		return Binding{}, Invalid
	}
	s.mu.Lock()
	if s.client == nil {
		s.mu.Unlock()
		return Binding{}, Off
	}
	if !s.limit("bind:" + pair) {
		s.mu.Unlock()
		return Binding{}, Limited
	}
	p := pending{Binding: Binding{ID: token(), Device: device, Center: s.config.centerID()}, nonce: token(), expires: s.now().Add(90 * time.Second)}
	s.challenges[pair] = p
	client := s.client
	s.mu.Unlock()
	_, err := send(ctx, client, p.Binding, Challenge, p.nonce, p.expires, s.now())
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.challenges[pair].ID != p.ID {
		return Binding{}, Expired
	}
	if err != nil {
		delete(s.challenges, pair)
		return Binding{}, err
	}
	return p.Binding, nil
}

func (s *Service) confirm(pair, id, proof string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.challenges[pair]
	if !ok || p.ID != id {
		return Expired
	}
	delete(s.challenges, pair)
	if !s.now().Before(p.expires) || subtle.ConstantTimeCompare([]byte(proof), []byte(p.nonce)) != 1 {
		return Expired
	}
	next := maps.Clone(s.bindings)
	next[pair] = p.Binding
	if err := s.save(next); err != nil {
		return Storage
	}
	delete(s.tests, pair)
	return nil
}

func (s *Service) SendTest(ctx context.Context, pair, id string) (string, error) {
	s.mu.Lock()
	b := s.active(pair)
	if b.ID == "" || id != "" && id != b.ID {
		s.mu.Unlock()
		return "", Unbound
	}
	if !s.limit("test:" + pair) {
		s.mu.Unlock()
		return "", Limited
	}
	client := s.client
	expires := s.now().Add(3 * time.Minute)
	s.mu.Unlock()
	msg, err := send(ctx, client, b, Test, "", expires, s.now())
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.client != client || s.active(pair) != b {
		return "", Unbound
	}
	s.tests[pair] = receipt{b, msg, expires}
	return msg, nil
}

func (s *Service) LastTest(ctx context.Context, pair string) (string, string, error) {
	s.mu.Lock()
	r := s.tests[pair]
	client := s.client
	ok := r.ID != "" && r.Binding == s.active(pair) && s.now().Before(r.expires)
	s.mu.Unlock()
	if !ok {
		return "", "", Unbound
	}
	page, err := client.ListDeliveries(ctx, r.messageID, "", 2)
	if err != nil {
		return "", "", Unavailable
	}
	for _, d := range page.Deliveries {
		if d.DeviceID == r.Device && d.MsgID == r.messageID {
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.client != client || s.tests[pair] != r || s.active(pair) != r.Binding {
				return "", "", Unbound
			}
			return r.messageID, d.Status, nil
		}
	}
	return "", "", Unmatched
}

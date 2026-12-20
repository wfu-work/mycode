package main

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	errInvalidPairCode = errors.New("invalid or expired pairing code")
	errUnauthorized    = errors.New("unauthorized")
)

// PairedDevice mirrors MyCode's remote-devices.json format so existing paired
// phones remain authenticated seamlessly after migrating to the plugin.
type PairedDevice struct {
	ID                    string    `json:"id"`
	ClientID              string    `json:"client_id,omitempty"`
	Name                  string    `json:"name"`
	TokenHash             string    `json:"token_hash"`
	APNSDeviceToken       string    `json:"apns_device_token,omitempty"`
	LiveActivityPushToken string    `json:"live_activity_push_token,omitempty"`
	PairedAt              time.Time `json:"paired_at"`
	LastSeenAt            time.Time `json:"last_seen_at"`
}

// PublicDevice is the redacted device view returned over GET /api/v1/devices.
type PublicDevice struct {
	HasMyPush    bool      `json:"has_mypush,omitempty"`
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	HasAPNS      bool      `json:"has_apns"`
	HasLiveToken bool      `json:"has_live_token"`
	PairedAt     time.Time `json:"paired_at"`
	LastSeenAt   time.Time `json:"last_seen_at"`
}

type pairingTicket struct {
	code      string
	expiresAt time.Time
}

type deviceAuthStore struct {
	onPreviewRemoved func(string)
	onRemoved        func(string)
	mu               sync.RWMutex
	path             string
	devices          map[string]*PairedDevice
	tickets          map[string]pairingTicket
}

func newDeviceAuthStore(path string) (*deviceAuthStore, error) {
	s := &deviceAuthStore{
		path:    strings.TrimSpace(path),
		devices: make(map[string]*PairedDevice),
		tickets: make(map[string]pairingTicket),
	}
	if s.path != "" {
		raw, err := os.ReadFile(s.path)
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		if len(raw) > 0 {
			var list []*PairedDevice
			if err := json.Unmarshal(raw, &list); err != nil {
				return nil, err
			}
			for _, d := range list {
				if d != nil && d.ID != "" && d.TokenHash != "" {
					s.devices[d.ID] = d
				}
			}
		}
	}
	return s, nil
}

func (s *deviceAuthStore) CreatePairingCode(ttl time.Duration) string {
	if ttl <= 0 {
		ttl = 10 * time.Minute
	}
	code := strings.ToUpper(randomHex(4))
	s.mu.Lock()
	s.pruneExpiredLocked(time.Now())
	s.tickets[code] = pairingTicket{code: code, expiresAt: time.Now().Add(ttl)}
	s.mu.Unlock()
	return code
}

func (s *deviceAuthStore) HasValidPairingCode(code string) bool {
	norm := strings.ToUpper(strings.TrimSpace(code))
	if norm == "" {
		return false
	}
	now := time.Now().UTC()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneExpiredLocked(now)
	tk, ok := s.tickets[norm]
	return ok && !now.After(tk.expiresAt)
}

func (s *deviceAuthStore) ExchangePairingCode(code, deviceName, clientID string) (PairedDevice, string, error) {
	norm := strings.ToUpper(strings.TrimSpace(code))
	now := time.Now().UTC()

	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneExpiredLocked(now)
	tk, ok := s.tickets[norm]
	if !ok || now.After(tk.expiresAt) {
		return PairedDevice{}, "", errInvalidPairCode
	}
	delete(s.tickets, norm)

	rawToken := "mycode_" + randomBase64(32)
	name := strings.TrimSpace(deviceName)
	if name == "" {
		name = "Mobile"
	}
	prev := maps.Clone(s.devices)
	cid := strings.TrimSpace(clientID)
	if cid != "" {
		for id, existing := range s.devices {
			if existing.ClientID == cid {
				delete(s.devices, id)
			}
		}
	}
	dev := &PairedDevice{
		ID:         "dev-" + randomHex(16),
		ClientID:   cid,
		Name:       name,
		TokenHash:  sha256Hex(rawToken),
		PairedAt:   now,
		LastSeenAt: now,
	}
	s.devices[dev.ID] = dev
	if err := s.persistLocked(); err != nil {
		s.devices = prev
		return PairedDevice{}, "", err
	}
	if s.onRemoved != nil || s.onPreviewRemoved != nil {
		for id := range prev {
			if s.devices[id] == nil {
				s.removed(id)
			}
		}
	}
	return *dev, rawToken, nil
}

func (s *deviceAuthStore) Authenticate(rawToken string) (PairedDevice, error) {
	tok := strings.TrimSpace(rawToken)
	if tok == "" {
		return PairedDevice{}, errUnauthorized
	}
	sum := sha256Hex(tok)
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, dev := range s.devices {
		if subtle.ConstantTimeCompare([]byte(dev.TokenHash), []byte(sum)) == 1 {
			dev.LastSeenAt = time.Now().UTC()
			return *dev, nil
		}
	}
	return PairedDevice{}, errUnauthorized
}

func (s *deviceAuthStore) ListDevices() []PublicDevice {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]PublicDevice, 0, len(s.devices))
	for _, d := range s.devices {
		out = append(out, PublicDevice{
			ID:           d.ID,
			Name:         d.Name,
			HasAPNS:      d.APNSDeviceToken != "",
			HasLiveToken: d.LiveActivityPushToken != "",
			PairedAt:     d.PairedAt,
			LastSeenAt:   d.LastSeenAt,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PairedAt.After(out[j].PairedAt) })
	return out
}

func (s *deviceAuthStore) paired(id string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.devices[id] != nil
}

func (s *deviceAuthStore) RevokeDevice(id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.devices[id]; !ok {
		return false, nil
	}
	prev := maps.Clone(s.devices)
	delete(s.devices, id)
	if err := s.persistLocked(); err != nil {
		s.devices = prev
		return false, err
	}
	s.removed(id)
	return true, nil
}

func (s *deviceAuthStore) UpdatePushTokens(deviceID, apnsToken, liveToken string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	dev, ok := s.devices[deviceID]
	if !ok {
		return errUnauthorized
	}
	if t := strings.TrimSpace(apnsToken); t != "" {
		dev.APNSDeviceToken = t
	}
	if t := strings.TrimSpace(liveToken); t != "" {
		dev.LiveActivityPushToken = t
	}
	return s.persistLocked()
}

func (s *deviceAuthStore) pruneExpiredLocked(now time.Time) {
	for k, tk := range s.tickets {
		if now.After(tk.expiresAt) {
			delete(s.tickets, k)
		}
	}
}

func (s *deviceAuthStore) persistLocked() error {
	if s.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	list := make([]*PairedDevice, 0, len(s.devices))
	for _, d := range s.devices {
		list = append(list, d)
	}
	raw, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func sha256Hex(v string) string {
	sum := sha256.Sum256([]byte(v))
	return hex.EncodeToString(sum[:])
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func randomBase64(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func (s *deviceAuthStore) removed(id string) {
	if s.onRemoved != nil {
		s.onRemoved(id)
	}
	if s.onPreviewRemoved != nil {
		s.onPreviewRemoved(id)
	}
}

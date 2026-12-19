// Package remote exposes MyCode's headless engine over a secure HTTP + SSE API
// designed for Tailscale (`tailscale serve`) and direct APNs push delivery.
package remote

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
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidPairCode = errors.New("invalid or expired pairing code")
	ErrUnauthorized    = errors.New("unauthorized")
)

// PairedDevice records one authorized mobile client. Only the SHA-256 hash of
// the issued bearer token is persisted on disk.
type PairedDevice struct {
	ID                    string    `json:"id"`
	ClientID              string    `json:"client_id,omitempty"`
	Name                  string    `json:"name"`
	TokenHash             string    `json:"token_hash"`
	APNSDeviceToken       string    `json:"apns_device_token,omitempty"`
	WorkflowNotifications bool      `json:"workflow_notifications,omitempty"`
	LiveActivityPushToken string    `json:"live_activity_push_token,omitempty"`
	PairedAt              time.Time `json:"paired_at"`
	LastSeenAt            time.Time `json:"last_seen_at"`
}

// PublicDevice is the redacted device view returned over the API.
type PublicDevice struct {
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

// AuthStore manages short-lived one-time pairing codes and persistent paired
// device tokens with atomic 0600 file storage.
type AuthStore struct {
	mu        sync.RWMutex
	path      string
	devices   map[string]*PairedDevice
	ephemeral map[string]*PairedDevice
	tickets   map[string]pairingTicket
	onRemoved func(string)
}

// NewAuthStore loads paired devices from path (if it exists) and returns a
// ready AuthStore. Empty path keeps storage in memory (useful for unit tests).
func NewAuthStore(path string) (*AuthStore, error) {
	s := &AuthStore{
		path:      path,
		devices:   map[string]*PairedDevice{},
		ephemeral: map[string]*PairedDevice{},
		tickets:   map[string]pairingTicket{},
	}
	if path != "" {
		raw, err := os.ReadFile(path)
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		if len(raw) > 0 {
			var list []*PairedDevice
			if err := json.Unmarshal(raw, &list); err != nil {
				return nil, err
			}
			// Re-pairing rotates credentials. A later request with an old token
			// must not make it win over a more recent pairing.
			latest := make(map[string]*PairedDevice)
			changed := false
			for _, d := range list {
				if d == nil || d.ID == "" || d.TokenHash == "" {
					continue
				}
				d.ClientID = strings.TrimSpace(d.ClientID)
				if d.ClientID != "" {
					if old := latest[d.ClientID]; old != nil {
						changed = true
						if old.PairedAt.After(d.PairedAt) {
							continue
						}
						delete(s.devices, old.ID)
					}
					latest[d.ClientID] = d
				}
				s.devices[d.ID] = d
			}
			if changed {
				if err := s.persistLocked(); err != nil {
					return nil, err
				}
			}
		}
	}
	return s, nil
}

// CreatePairingCode generates a single-use random pairing code valid for ttl.
func (s *AuthStore) CreatePairingCode(ttl time.Duration) string {
	if ttl <= 0 {
		ttl = 10 * time.Minute
	}
	code := strings.ToUpper(randomTokenHex(4)) // 8 hex chars, easy to scan or type
	s.mu.Lock()
	s.pruneExpiredTicketsLocked(time.Now())
	s.tickets[code] = pairingTicket{code: code, expiresAt: time.Now().Add(ttl)}
	s.mu.Unlock()
	return code
}

// MintEphemeralToken creates an in-memory bearer token for internal loopback
// clients (such as scoped `mycode mcp` sessions). It is never written to disk
// and never exposed in ListDevices.
func (s *AuthStore) MintEphemeralToken(name string) string {
	tok := randomTokenBase64(32)
	now := time.Now().UTC()
	dev := &PairedDevice{
		ID:         "ephemeral-" + randomTokenHex(6),
		Name:       strings.TrimSpace(name),
		TokenHash:  hashToken(tok),
		PairedAt:   now,
		LastSeenAt: now,
	}
	s.mu.Lock()
	if s.ephemeral == nil {
		s.ephemeral = map[string]*PairedDevice{}
	}
	s.ephemeral[dev.ID] = dev
	s.mu.Unlock()
	return tok
}

// ExchangePairingCode validates and consumes code, issuing a new long-lived
// bearer token and persisting the hashed device record.
func (s *AuthStore) ExchangePairingCode(code, deviceName string) (PairedDevice, string, error) {
	return s.ExchangePairingCodeForClient(code, deviceName, "")
}

// ExchangePairingCodeForClient validates code and replaces any previous paired
// record matching clientID so re-pairing the same physical phone never creates
// duplicate ghost entries.
func (s *AuthStore) ExchangePairingCodeForClient(code, deviceName, clientID string) (PairedDevice, string, error) {
	norm := strings.ToUpper(strings.TrimSpace(code))
	now := time.Now().UTC()

	s.mu.Lock()
	defer s.mu.Unlock()

	s.pruneExpiredTicketsLocked(now)
	tk, ok := s.tickets[norm]
	if !ok || now.After(tk.expiresAt) {
		return PairedDevice{}, "", ErrInvalidPairCode
	}
	delete(s.tickets, norm)

	rawToken := "mycode_" + randomTokenBase64(32)
	name := strings.TrimSpace(deviceName)
	if name == "" {
		name = "iPhone"
	}
	previous := maps.Clone(s.devices)
	cid := strings.TrimSpace(clientID)
	if cid != "" {
		for id, existing := range s.devices {
			if existing.ClientID == cid {
				delete(s.devices, id)
			}
		}
	}
	dev := &PairedDevice{
		ID:         "dev-" + randomTokenHex(4),
		ClientID:   cid,
		Name:       name,
		TokenHash:  hashToken(rawToken),
		PairedAt:   now,
		LastSeenAt: now,
	}
	s.devices[dev.ID] = dev
	if err := s.persistLocked(); err != nil {
		s.devices = previous
		return PairedDevice{}, "", err
	}
	if s.onRemoved != nil {
		for id := range previous {
			if s.devices[id] == nil {
				s.onRemoved(id)
			}
		}
	}
	return *dev, rawToken, nil
}

// Authenticate verifies a bearer token in constant time and returns the device.
func (s *AuthStore) Authenticate(rawToken string) (PairedDevice, error) {
	tok := strings.TrimSpace(rawToken)
	if tok == "" {
		return PairedDevice{}, ErrUnauthorized
	}
	sum := hashToken(tok)

	s.mu.Lock()
	defer s.mu.Unlock()
	for _, dev := range s.devices {
		if subtle.ConstantTimeCompare([]byte(dev.TokenHash), []byte(sum)) == 1 {
			dev.LastSeenAt = time.Now().UTC()
			return *dev, nil
		}
	}
	for _, dev := range s.ephemeral {
		if subtle.ConstantTimeCompare([]byte(dev.TokenHash), []byte(sum)) == 1 {
			dev.LastSeenAt = time.Now().UTC()
			return *dev, nil
		}
	}
	return PairedDevice{}, ErrUnauthorized
}

// UpdatePushTokens stores the device's APNs device token and/or ActivityKit
// Live Activity remote push token.
func (s *AuthStore) UpdatePushTokens(deviceID, apnsToken, liveActivityToken string) error {
	return s.updatePushSettings(deviceID, apnsToken, liveActivityToken, nil)
}

// A device must opt into workflow pushes explicitly. ActivityKit updates from
// older clients carry no preference and must not change the existing setting.
func (s *AuthStore) updatePushSettings(deviceID, apnsToken, liveActivityToken string, workflows *bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	dev, ok := s.devices[deviceID]
	if !ok {
		return ErrUnauthorized
	}
	previous := *dev
	if workflows != nil {
		dev.WorkflowNotifications = *workflows
	}
	if t := strings.TrimSpace(apnsToken); t != "" {
		dev.APNSDeviceToken = t
	}
	if t := strings.TrimSpace(liveActivityToken); t != "" {
		dev.LiveActivityPushToken = t
	}
	dev.LastSeenAt = time.Now().UTC()
	if err := s.persistLocked(); err != nil {
		*dev = previous
		return err
	}
	return nil
}

// ListDevices returns all paired devices with token hashes redacted.
func (s *AuthStore) ListDevices() []PublicDevice {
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
	return out
}

// SnapshotPushTargets returns a copy of all paired devices for push dispatch.
func (s *AuthStore) SnapshotPushTargets() []PairedDevice {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]PairedDevice, 0, len(s.devices))
	for _, d := range s.devices {
		out = append(out, *d)
	}
	return out
}

// A reinstalled phone can have multiple pairings for the same token. Use
// the newest pairing's preference for both delivery and capability discovery.
func (s *AuthStore) workflowPushTargets() map[string]PairedDevice {
	targets := make(map[string]PairedDevice)
	for _, d := range s.SnapshotPushTargets() {
		if d.APNSDeviceToken == "" {
			continue
		}
		curr, ok := targets[d.APNSDeviceToken]
		if !ok || d.PairedAt.After(curr.PairedAt) || (d.PairedAt.Equal(curr.PairedAt) && d.ID > curr.ID) {
			targets[d.APNSDeviceToken] = d
		}
	}
	for token, dev := range targets {
		if !dev.WorkflowNotifications {
			delete(targets, token)
		}
	}
	return targets
}

// RevokeDevice removes deviceID immediately so its bearer token is rejected.
func (s *AuthStore) RevokeDevice(deviceID string) bool {
	revoked, _ := s.revokeDevice(deviceID)
	return revoked
}

func (s *AuthStore) revokeDevice(deviceID string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	dev, ok := s.devices[deviceID]
	if !ok {
		return false, nil
	}
	delete(s.devices, deviceID)
	if err := s.persistLocked(); err != nil {
		s.devices[deviceID] = dev
		return false, err
	}
	if s.onRemoved != nil {
		s.onRemoved(deviceID)
	}
	return true, nil
}

func (s *AuthStore) paired(id string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.devices[id] != nil
}

func (s *AuthStore) pruneExpiredTicketsLocked(now time.Time) {
	for k, tk := range s.tickets {
		if now.After(tk.expiresAt) {
			delete(s.tickets, k)
		}
	}
}

func (s *AuthStore) persistLocked() error {
	if s.path == "" {
		return nil
	}
	list := make([]*PairedDevice, 0, len(s.devices))
	for _, d := range s.devices {
		list = append(list, d)
	}
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func randomTokenHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func randomTokenBase64(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

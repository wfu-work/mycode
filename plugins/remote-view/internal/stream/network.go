package stream

import (
	"context"
	"crypto/rand"
	"errors"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/turn/v5"
	rtc "github.com/pion/webrtc/v4"
)

var ErrNetwork = errors.New("invalid remote view network configuration")

// TURN is short lived. Never place the shared TURN REST secret in a grant,
// SDP, SDUI tree or signaling response.
type TURN struct {
	URLs       []string `json:"urls"`
	Username   string   `json:"username"`
	Credential string   `json:"credential"`
}

type Network struct {
	STUN      string `json:"stun,omitempty"`
	TURN      *TURN  `json:"turn,omitempty"`
	RelayOnly bool   `json:"relay_only,omitempty"`
}

type Pair struct {
	Sender, Viewer Network
}

func validAddress(addr string) bool {
	h, p, err := net.SplitHostPort(addr)
	n, e := strconv.ParseUint(p, 10, 16)
	if err != nil || e != nil || n == 0 || h == "" || len(h) > 253 {
		return false
	}
	if net.ParseIP(h) != nil {
		return true
	}
	if strings.ContainsAny(addr, "[]") {
		return false
	}
	for _, label := range strings.Split(h, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '-') {
				return false
			}
		}
	}
	return true
}

func validTURN(raw string) bool {
	scheme, rest, ok := strings.Cut(raw, ":")
	addr, q, hasQuery := strings.Cut(rest, "?")
	if !ok || !validAddress(addr) {
		return false
	}
	switch scheme {
	case "turn":
		return !hasQuery || q == "transport=udp" || q == "transport=tcp"
	case "turns":
		return !hasQuery || q == "transport=tcp"
	}
	return false
}

// Build one immutable network profile per local grant. Re-fetching sources
// must not mint another username or extend an existing credential.
func NewPair(config map[string]any, ttl time.Duration) (Pair, error) {
	for _, key := range []string{"preview_transport", "preview_turn", "preview_turn_secret", "preview_stun"} {
		if v, ok := config[key]; ok && v != nil {
			if _, valid := v.(string); !valid {
				return Pair{}, ErrNetwork
			}
		}
	}
	read := func(key string) string { v, _ := config[key].(string); return strings.TrimSpace(v) }
	var pair Pair
	mode := read("preview_transport")
	if mode != "relay" {
		if stun := read("preview_stun"); stun != "" {
			addr, ok := strings.CutPrefix(stun, "stun:")
			if !ok || !validAddress(addr) {
				return Pair{}, ErrNetwork
			}
			pair.Sender.STUN, pair.Viewer.STUN = stun, stun
		}
	}
	switch mode {
	case "", "direct":
		return pair, nil
	case "auto", "relay":
	default:
		return Pair{}, ErrNetwork
	}
	secret := read("preview_turn_secret")
	if len([]rune(secret)) < 16 || len(secret) > 512 || ttl <= 0 || ttl > time.Hour {
		return Pair{}, ErrNetwork
	}
	urls := strings.Split(read("preview_turn"), ",")
	if len(urls) > 3 {
		return Pair{}, ErrNetwork
	}
	for i, v := range urls {
		urls[i] = strings.TrimSpace(v)
		if !validTURN(urls[i]) {
			return Pair{}, ErrNetwork
		}
	}
	for _, profile := range []*Network{&pair.Viewer, &pair.Sender} {
		user, pass, err := turn.GenerateLongTermTURNRESTCredentials(secret, rand.Text(), ttl)
		if err != nil {
			return Pair{}, ErrNetwork
		}
		profile.TURN = &TURN{urls, user, pass}
		profile.RelayOnly = mode == "relay"
	}
	return pair, nil
}

func (n Network) Configuration() (rtc.Configuration, error) {
	var cfg rtc.Configuration
	if n.RelayOnly {
		if n.TURN == nil {
			return cfg, ErrNetwork
		}
		cfg.ICETransportPolicy = rtc.ICETransportPolicyRelay
	} else if n.STUN != "" {
		cfg.ICEServers = append(cfg.ICEServers, rtc.ICEServer{URLs: []string{n.STUN}})
	}
	if t := n.TURN; t != nil {
		if len(t.URLs) == 0 || t.Username == "" || t.Credential == "" {
			return rtc.Configuration{}, ErrNetwork
		}
		cfg.ICEServers = append(cfg.ICEServers, rtc.ICEServer{URLs: t.URLs, Username: t.Username, Credential: t.Credential})
	}
	return cfg, nil
}

// In forced mode reject old clients offering host/srflx candidates. Neither
// an absent relay nor a malformed candidate permits falling back to direct.
func relaySDP(raw string) bool {
	found := false
	for _, line := range strings.Split(raw, "\n") {
		if candidate, ok := strings.CutPrefix(strings.TrimSpace(line), "a=candidate:"); ok {
			c, err := ice.UnmarshalCandidate(candidate)
			if err != nil || c.Type() != ice.CandidateTypeRelay {
				return false
			}
			found = true
		}
	}
	return found
}

// ProbeRelay verifies that the configured server issues a real allocation.
// No capture, signaling request, phone grant or SDP leaves this function.
func ProbeRelay(ctx context.Context, n Network) error {
	if n.TURN == nil {
		return ErrNetwork
	}
	n.RelayOnly = true
	cfg, err := n.Configuration()
	if err != nil {
		return err
	}
	pc, err := rtc.NewPeerConnection(cfg)
	if err != nil {
		return err
	}
	defer pc.Close()
	if _, err = pc.CreateDataChannel("probe", nil); err != nil {
		return err
	}
	offer, err := pc.CreateOffer(nil)
	if err != nil {
		return err
	}
	if err = gather(ctx, pc, offer, n); err != nil {
		return err
	}
	if !relaySDP(pc.LocalDescription().SDP) {
		return ErrNetwork
	}
	return nil
}

// Pion bundles the data and video transports. Once TURN is available,
// allow time for alternative interfaces without blocking on a dead URL.
func gather(ctx context.Context, pc *rtc.PeerConnection, desc rtc.SessionDescription, n Network) error {
	complete := rtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(desc); err != nil {
		return err
	}
	timeout := time.NewTimer(6 * time.Second)
	defer timeout.Stop()
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timeout.C:
			if n.TURN == nil || n.RelayOnly {
				return context.DeadlineExceeded
			}
			return nil // Auto can still use direct candidates.
		case <-complete:
			return nil
		case <-tick.C:
			if n.TURN != nil && strings.Contains(pc.LocalDescription().SDP, " typ relay") {
				return nil
			}
		}
	}
}

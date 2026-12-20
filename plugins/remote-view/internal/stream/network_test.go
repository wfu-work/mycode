package stream

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/pion/turn/v5"
	rtc "github.com/pion/webrtc/v4"
)

func TestNetworkPolicies(t *testing.T) {
	for _, mode := range []string{"", "direct", "auto", "relay"} {
		t.Run("policy_"+mode, func(t *testing.T) {
			pair, err := NewPair(map[string]any{
				"preview_stun": "stun:stun.example:3478", "preview_transport": mode,
				"preview_turn":        "turn:host.test:3478?transport=udp, turns:host.test:443?transport=tcp",
				"preview_turn_secret": "synthetic-test-secret",
			}, time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			for _, profile := range []Network{pair.Sender, pair.Viewer} {
				config, err := profile.Configuration()
				if err != nil {
					t.Fatal(err)
				}
				if (config.ICETransportPolicy == rtc.ICETransportPolicyRelay) != (mode == "relay") {
					t.Fatal("wrong policy")
				}
				if mode == "relay" && profile.STUN != "" {
					t.Fatal("relay-only included STUN")
				}
				if (mode == "direct" || mode == "") && profile.TURN != nil {
					t.Fatal("TURN unexpectedly active")
				}
				if mode == "auto" && len(config.ICEServers) != 2 {
					t.Fatal("missing automatic path")
				}
				if mode == "relay" || mode == "auto" {
					if profile.TURN == nil || len(profile.TURN.URLs) != 2 || !strings.Contains(profile.TURN.Username, ":") || profile.TURN.Credential == "" {
						t.Fatal("missing ephemeral credential")
					}
					if pair.Sender.TURN.Username == pair.Viewer.TURN.Username || pair.Sender.TURN.Credential == pair.Viewer.TURN.Credential {
						t.Fatal("shared identity")
					}
				}
			}
		})
	}
}

func TestInvalidNetworkFailsClosed(t *testing.T) {
	for _, mode := range []any{"bad", true, "relay", "auto"} {
		if _, err := NewPair(map[string]any{"preview_transport": mode}, time.Minute); err == nil {
			t.Fatal("missing configuration", mode)
		}
	}
	if _, err := (Network{RelayOnly: true}).Configuration(); err == nil {
		t.Fatal("relay fallback")
	}
	for _, stun := range []string{"http://host", "turn:a:33", "stun:host:999999", "stun:user@host:456", "stun:host:0"} {
		if _, err := NewPair(map[string]any{"preview_stun": stun}, time.Minute); err == nil {
			t.Error(stun)
		}
	}
	for _, endpoint := range []string{"stun:host:3478", "turn:user@host:3478", "turn:host:0", "turn:host:65536", "turn:host:3478#bad", "turn:host:3478?transport=tls", "turns:host:5349?transport=udp", "turn:host:3478,", "turn://host:3478", "turn:ho st:3478", "turn:[::1]:3478?transport=tcp&bad=1"} {
		if _, err := NewPair(map[string]any{"preview_transport": "relay", "preview_turn": endpoint, "preview_turn_secret": "synthetic-test-secret"}, time.Minute); err == nil {
			t.Error(endpoint)
		}
	}
	if !validTURN("turn:[2001:db8::1]:3478") || !validTURN("turns:turn.example:443") {
		t.Fatal("invalid good address")
	}
}

func TestForcedRelayRequiresExclusivelyRelayCandidates(t *testing.T) {
	const relay = "a=candidate:1 1 udp 1677734911 192.0.2.4 3478 typ relay raddr 192.0.2.1 rport 58000\r\n"
	const direct = "a=candidate:2 1 udp 2130706431 192.0.2.2 40000 typ host\r\n"
	if !relaySDP(relay) || relaySDP(direct) || relaySDP(relay+direct) || relaySDP("a=candidate:bad") || relaySDP("") {
		t.Fatal("relay policy")
	}
}

func TestTURNLifetimeMatchesLocalTrustLimit(t *testing.T) {
	cfg := map[string]any{"preview_transport": "relay", "preview_turn": "turn:host.test:3478", "preview_turn_secret": "synthetic-test-secret"}
	for _, duration := range []time.Duration{0, 10 * time.Minute, 30 * time.Minute, time.Hour, time.Hour + time.Second} {
		_, err := NewPair(cfg, duration)
		if (err == nil) != (duration > 0 && duration <= time.Hour) {
			t.Fatalf("duration %v: %v", duration, err)
		}
	}
}

func TestProbeRequiresRealAllocation(t *testing.T) {
	if err := ProbeRelay(t.Context(), Network{}); !errors.Is(err, ErrNetwork) {
		t.Fatal("direct is not a successful probe")
	}
	conn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	const key = "probe-test-key-synthetic"
	server, err := turn.NewServer(turn.ServerConfig{Realm: "test.invalid", AuthHandler: turn.LongTermTURNRESTAuthHandler(key, nil),
		PacketConnConfigs: []turn.PacketConnConfig{{
			PacketConn: conn, PermissionHandler: func(net.Addr, net.IP) bool { return false },
			RelayAddressGenerator: &turn.RelayAddressGeneratorStatic{RelayAddress: net.IPv4(192, 0, 2, 44), Address: "127.0.0.1"},
		}}})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	for _, secret := range []string{key, "different-test-secret"} {
		pair, err := NewPair(map[string]any{"preview_transport": "auto", "preview_turn": "turn:" + conn.LocalAddr().String() + "?transport=udp", "preview_turn_secret": secret}, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		err = ProbeRelay(ctx, pair.Sender)
		cancel()
		if (err == nil) != (secret == key) {
			t.Fatalf("unexpected probe result %v", err)
		}
		if pair.Sender.RelayOnly {
			t.Fatal("probe mutated connection policy")
		}
	}
}

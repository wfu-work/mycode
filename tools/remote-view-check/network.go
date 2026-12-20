package main

import (
	"crypto/rand"
	"net"
	"time"

	"github.com/pion/turn/v5"
	"mycode-plugin-remote-view/internal/stream"
)

// A short-lived authenticated loopback TURN service for this check only.
// Neither the listener nor any allocation can reach a non-loopback peer.
func localTURN() (stream.Pair, func(), error) {
	conn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		return stream.Pair{}, nil, err
	}
	secret := rand.Text()
	mode := "relay"
	if *auto {
		mode = "auto"
	}
	pair, err := stream.NewPair(map[string]any{
		"preview_transport":   mode,
		"preview_turn":        "turn:" + conn.LocalAddr().String() + "?transport=udp",
		"preview_turn_secret": secret,
	}, time.Minute)
	if err != nil {
		conn.Close()
		return stream.Pair{}, nil, err
	}
	srv, err := turn.NewServer(turn.ServerConfig{
		Realm:       "fixture.invalid",
		AuthHandler: turn.LongTermTURNRESTAuthHandler(secret, nil),
		PacketConnConfigs: []turn.PacketConnConfig{{
			PacketConn:            conn,
			PermissionHandler:     func(_ net.Addr, ip net.IP) bool { return ip.IsLoopback() },
			RelayAddressGenerator: &turn.RelayAddressGeneratorStatic{RelayAddress: net.ParseIP("127.0.0.1"), Address: "127.0.0.1"},
		}},
	})
	if err != nil {
		conn.Close()
		return stream.Pair{}, nil, err
	}
	return pair, func() {
		// Peer shutdown releases allocations asynchronously. Let the local
		// server process those releases before closing its UDP listener.
		deadline := time.Now().Add(time.Second)
		for srv.AllocationCount() > 0 && time.Now().Before(deadline) {
			<-time.After(10 * time.Millisecond)
		}
		_ = srv.Close()
	}, nil
}

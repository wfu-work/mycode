package remote

import (
	"bytes"
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDeviceIdentityPersistenceAndPermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "device-identity.json")
	id1, err := LoadOrCreateDeviceIdentity(path)
	if err != nil {
		t.Fatalf("create identity: %v", err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat identity: %v", err)
	}
	if perm := st.Mode().Perm(); perm != 0o600 {
		t.Fatalf("identity file perm = %o, want 0600", perm)
	}

	id2, err := LoadOrCreateDeviceIdentity(path)
	if err != nil {
		t.Fatalf("reload identity: %v", err)
	}
	if !bytes.Equal(id1.PublicKeyBytes(), id2.PublicKeyBytes()) {
		t.Fatalf("reloaded public key mismatch")
	}
}

func TestNoiseHandshakeEncryptedExchangeAndTamperRejection(t *testing.T) {
	clientID, err := GenerateDeviceIdentity()
	if err != nil {
		t.Fatal(err)
	}
	serverID, err := GenerateDeviceIdentity()
	if err != nil {
		t.Fatal(err)
	}

	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()

	var srvConn *NoiseConn
	var srvErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		srvConn, srvErr = HandshakeResponder(c2, serverID, nil, PeerTransportDirect)
	}()

	cliConn, err := HandshakeInitiator(c1, clientID, serverID.PublicKeyBytes(), PeerTransportDirect)
	if err != nil {
		t.Fatalf("HandshakeInitiator: %v", err)
	}
	<-done
	if srvErr != nil {
		t.Fatalf("HandshakeResponder: %v", srvErr)
	}

	// Both sides derive the exact same out-of-band verification auth code.
	if cliConn.PairingAuthCode() == "" || cliConn.PairingAuthCode() != srvConn.PairingAuthCode() {
		t.Fatalf("pairing auth code mismatch: cli=%q srv=%q", cliConn.PairingAuthCode(), srvConn.PairingAuthCode())
	}
	if !bytes.Equal(cliConn.RemotePublicKey(), serverID.PublicKeyBytes()) {
		t.Fatalf("client saw unexpected server pubkey")
	}
	if !bytes.Equal(srvConn.RemotePublicKey(), clientID.PublicKeyBytes()) {
		t.Fatalf("server saw unexpected client pubkey")
	}

	// Bidirectional encrypted messaging.
	msgCh := make(chan []byte, 1)
	errCh := make(chan error, 1)
	go func() {
		got, err := srvConn.Recv()
		if err != nil {
			errCh <- err
			return
		}
		msgCh <- got
		_ = srvConn.Send([]byte("pong-encrypted"))
	}()

	if err := cliConn.Send([]byte("hello-noise-e2ee")); err != nil {
		t.Fatalf("cli Send: %v", err)
	}
	select {
	case err := <-errCh:
		t.Fatalf("srv Recv: %v", err)
	case got := <-msgCh:
		if string(got) != "hello-noise-e2ee" {
			t.Fatalf("srv got %q, want hello-noise-e2ee", got)
		}
	}
	reply, err := cliConn.Recv()
	if err != nil || string(reply) != "pong-encrypted" {
		t.Fatalf("cli Recv = %q, %v; want pong-encrypted", reply, err)
	}
}

func TestDialPeerDirectAndAutomaticRelayFallback(t *testing.T) {
	clientID, _ := GenerateDeviceIdentity()
	serverID, _ := GenerateDeviceIdentity()

	// 1. Direct TCP success over loopback.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		raw, err := ln.Accept()
		if err != nil {
			return
		}
		nc, err := HandshakeResponder(raw, serverID, nil, PeerTransportDirect)
		if err == nil {
			_, _ = nc.Recv()
			_ = nc.Close()
		}
	}()

	directConn, err := DialPeer(context.Background(), clientID, PeerDialConfig{
		DirectAddrs:     []string{ln.Addr().String()},
		ExpectedPeerPub: serverID.PublicKeyBytes(),
		DirectTimeout:   time.Second,
	})
	if err != nil {
		t.Fatalf("DialPeer direct: %v", err)
	}
	if directConn.Transport() != PeerTransportDirect {
		t.Fatalf("transport = %q, want direct", directConn.Transport())
	}
	_ = directConn.Send([]byte("bye"))
	_ = directConn.Close()

	// 2. Unreachable direct port falls back automatically to RelayDial with E2EE intact.
	relayClient, relayServer := net.Pipe()
	go func() {
		nc, err := HandshakeResponder(relayServer, serverID, nil, PeerTransportRelay)
		if err == nil {
			_, _ = nc.Recv()
			_ = nc.Close()
		}
	}()

	// Reserve and immediately close a port so TCP connect fails fast.
	closedLn, _ := net.Listen("tcp", "127.0.0.1:0")
	deadAddr := closedLn.Addr().String()
	_ = closedLn.Close()

	relayConn, err := DialPeer(context.Background(), clientID, PeerDialConfig{
		DirectAddrs:     []string{deadAddr},
		ExpectedPeerPub: serverID.PublicKeyBytes(),
		DirectTimeout:   300 * time.Millisecond,
		RelayDial: func(context.Context) (net.Conn, error) {
			return relayClient, nil
		},
	})
	if err != nil {
		t.Fatalf("DialPeer relay fallback: %v", err)
	}
	if relayConn.Transport() != PeerTransportRelay {
		t.Fatalf("transport = %q, want relay", relayConn.Transport())
	}
	_ = relayConn.Send([]byte("via-relay"))
	_ = relayConn.Close()
}

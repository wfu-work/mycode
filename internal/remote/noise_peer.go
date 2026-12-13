package remote

import (
	"bytes"
	"context"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/chacha20poly1305"
)

const (
	noiseProtocolName  = "mycode-noise-x25519-chacha20poly1305-v1"
	noiseKeySize       = 32
	noiseMaxFrameBytes = 4 << 20 // 4 MiB max encrypted payload frame
	noiseHandshakeTTL  = 10 * time.Second
)

// PeerTransportMode reports whether a P2P Noise connection connected directly
// (LAN/Tailscale) or fell back to the Relay server.
type PeerTransportMode string

const (
	PeerTransportDirect PeerTransportMode = "direct"
	PeerTransportRelay  PeerTransportMode = "relay"
)

// DeviceIdentity holds a persistent X25519 static keypair used to authenticate
// direct Noise E2EE peer connections.
type DeviceIdentity struct {
	privateKey *ecdh.PrivateKey
	publicKey  *ecdh.PublicKey
	CreatedAt  time.Time
}

type persistedDeviceIdentity struct {
	Version    int       `json:"version"`
	PrivateKey string    `json:"private_key_b64"`
	PublicKey  string    `json:"public_key_b64"`
	CreatedAt  time.Time `json:"created_at"`
}

// GenerateDeviceIdentity creates a fresh X25519 static device identity.
func GenerateDeviceIdentity() (*DeviceIdentity, error) {
	priv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("noise: generate x25519 identity: %w", err)
	}
	return &DeviceIdentity{
		privateKey: priv,
		publicKey:  priv.PublicKey(),
		CreatedAt:  time.Now().UTC(),
	}, nil
}

// LoadOrCreateDeviceIdentity loads the persistent X25519 identity from path,
// generating and atomically saving a new 0600 file if it does not exist yet.
func LoadOrCreateDeviceIdentity(path string) (*DeviceIdentity, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return GenerateDeviceIdentity()
	}
	raw, err := os.ReadFile(path)
	if err == nil && len(raw) > 0 {
		var disk persistedDeviceIdentity
		if uerr := json.Unmarshal(raw, &disk); uerr != nil {
			return nil, fmt.Errorf("noise: decode identity %s: %w", path, uerr)
		}
		privBytes, derr := base64.StdEncoding.DecodeString(strings.TrimSpace(disk.PrivateKey))
		if derr != nil {
			return nil, fmt.Errorf("noise: decode private key: %w", derr)
		}
		priv, kerr := ecdh.X25519().NewPrivateKey(privBytes)
		if kerr != nil {
			return nil, fmt.Errorf("noise: parse x25519 private key: %w", kerr)
		}
		return &DeviceIdentity{
			privateKey: priv,
			publicKey:  priv.PublicKey(),
			CreatedAt:  disk.CreatedAt,
		}, nil
	}
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}

	id, err := GenerateDeviceIdentity()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	disk := persistedDeviceIdentity{
		Version:    1,
		PrivateKey: base64.StdEncoding.EncodeToString(id.privateKey.Bytes()),
		PublicKey:  base64.StdEncoding.EncodeToString(id.publicKey.Bytes()),
		CreatedAt:  id.CreatedAt,
	}
	encoded, err := json.MarshalIndent(disk, "", "  ")
	if err != nil {
		return nil, err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, encoded, 0o600); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return nil, err
	}
	return id, nil
}

// PublicKeyBytes returns the raw 32-byte X25519 public key.
func (id *DeviceIdentity) PublicKeyBytes() []byte {
	return append([]byte(nil), id.publicKey.Bytes()...)
}

// Fingerprint returns a short human-readable SHA-256 fingerprint of the public key.
func (id *DeviceIdentity) Fingerprint() string {
	sum := sha256.Sum256(id.publicKey.Bytes())
	return strings.ToUpper(hex.EncodeToString(sum[:8]))
}

// NoiseConn is an authenticated, encrypted, length-prefixed ChaCha20-Poly1305
// stream over any net.Conn (direct TCP or relayed byte tunnel).
type NoiseConn struct {
	raw        net.Conn
	remotePub  []byte
	authCode   string
	transport  PeerTransportMode
	sendAEAD   cipher.AEAD
	recvAEAD   cipher.AEAD
	sendMu     sync.Mutex
	recvMu     sync.Mutex
	sendNonce  uint64
	recvNonce  uint64
	handshakeH []byte
}

// RemotePublicKey returns the authenticated peer's 32-byte X25519 static public key.
func (c *NoiseConn) RemotePublicKey() []byte {
	return append([]byte(nil), c.remotePub...)
}

// PairingAuthCode returns a human-verifiable XXXX-XXXX short authentication string
// derived from the handshake transcript for out-of-band pairing confirmation.
func (c *NoiseConn) PairingAuthCode() string { return c.authCode }

// Transport returns PeerTransportDirect or PeerTransportRelay.
func (c *NoiseConn) Transport() PeerTransportMode { return c.transport }

// Close closes the underlying transport connection.
func (c *NoiseConn) Close() error { return c.raw.Close() }

// Send encrypts plaintext as one authenticated AEAD frame with monotonic nonce.
func (c *NoiseConn) Send(plaintext []byte) error {
	if len(plaintext) > noiseMaxFrameBytes {
		return fmt.Errorf("noise: plaintext exceeds max frame size (%d)", noiseMaxFrameBytes)
	}
	c.sendMu.Lock()
	defer c.sendMu.Unlock()

	if c.sendNonce == ^uint64(0) {
		return errors.New("noise: send nonce exhausted; re-handshake required")
	}
	var nonce [chacha20poly1305.NonceSize]byte
	binary.LittleEndian.PutUint64(nonce[4:], c.sendNonce)
	c.sendNonce++

	sealed := c.sendAEAD.Seal(nil, nonce[:], plaintext, c.handshakeH)
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(sealed)))
	if err := writeFull(c.raw, hdr[:]); err != nil {
		return err
	}
	return writeFull(c.raw, sealed)
}

// Recv reads, verifies, and decrypts the next AEAD frame.
func (c *NoiseConn) Recv() ([]byte, error) {
	c.recvMu.Lock()
	defer c.recvMu.Unlock()

	var hdr [4]byte
	if _, err := io.ReadFull(c.raw, hdr[:]); err != nil {
		return nil, err
	}
	frameLen := binary.BigEndian.Uint32(hdr[:])
	if frameLen < chacha20poly1305.Overhead || frameLen > noiseMaxFrameBytes+chacha20poly1305.Overhead {
		return nil, fmt.Errorf("noise: invalid frame length %d", frameLen)
	}
	buf := make([]byte, frameLen)
	if _, err := io.ReadFull(c.raw, buf); err != nil {
		return nil, err
	}

	if c.recvNonce == ^uint64(0) {
		return nil, errors.New("noise: recv nonce exhausted")
	}
	var nonce [chacha20poly1305.NonceSize]byte
	binary.LittleEndian.PutUint64(nonce[4:], c.recvNonce)
	c.recvNonce++

	plain, err := c.recvAEAD.Open(nil, nonce[:], buf, c.handshakeH)
	if err != nil {
		return nil, fmt.Errorf("noise: authentication failed: %w", err)
	}
	return plain, nil
}

// HandshakeInitiator performs the client side of an authenticated X25519 +
// HKDF-SHA256 + ChaCha20-Poly1305 Noise-style handshake.
// If expectedPeerPub is non-empty, the remote static public key must match it.
func HandshakeInitiator(conn net.Conn, local *DeviceIdentity, expectedPeerPub []byte, mode PeerTransportMode) (*NoiseConn, error) {
	if local == nil {
		return nil, errors.New("noise: local identity required")
	}
	_ = conn.SetDeadline(time.Now().Add(noiseHandshakeTTL))
	defer func() { _ = conn.SetDeadline(time.Time{}) }()

	ephemPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	ephemPub := ephemPriv.PublicKey().Bytes()
	localPub := local.publicKey.Bytes()

	// Message 1: initiator sends (e_i || s_i) = 64 bytes.
	msg1 := append(append([]byte(nil), ephemPub...), localPub...)
	if err := writeFull(conn, msg1); err != nil {
		return nil, fmt.Errorf("noise: write client hello: %w", err)
	}

	// Message 2: responder replies (e_r || s_r) = 64 bytes.
	var msg2 [64]byte
	if _, err := io.ReadFull(conn, msg2[:]); err != nil {
		return nil, fmt.Errorf("noise: read server hello: %w", err)
	}
	remoteEphem, err := ecdh.X25519().NewPublicKey(msg2[:32])
	if err != nil {
		return nil, fmt.Errorf("noise: invalid peer ephemeral key: %w", err)
	}
	remoteStatic, err := ecdh.X25519().NewPublicKey(msg2[32:64])
	if err != nil {
		return nil, fmt.Errorf("noise: invalid peer static key: %w", err)
	}
	if len(expectedPeerPub) > 0 && subtle.ConstantTimeCompare(remoteStatic.Bytes(), expectedPeerPub) != 1 {
		return nil, errors.New("noise: remote static public key mismatch")
	}

	nc, err := deriveNoiseSession(conn, true, ephemPriv, local.privateKey, remoteEphem, remoteStatic, msg1, msg2[:], mode)
	if err != nil {
		return nil, err
	}

	// Mutual key-confirmation exchange.
	if err := nc.Send([]byte("MYCODE_NOISE_INIT_OK")); err != nil {
		return nil, fmt.Errorf("noise: send initiator confirm: %w", err)
	}
	ack, err := nc.Recv()
	if err != nil || !bytes.Equal(ack, []byte("MYCODE_NOISE_RESP_OK")) {
		return nil, errors.New("noise: responder key confirmation failed")
	}
	return nc, nil
}

// HandshakeResponder performs the server side of the Noise-style handshake.
// If authorizePeer is non-nil, it is called with the remote static public key before finalizing.
func HandshakeResponder(conn net.Conn, local *DeviceIdentity, authorizePeer func(remotePub []byte) error, mode PeerTransportMode) (*NoiseConn, error) {
	if local == nil {
		return nil, errors.New("noise: local identity required")
	}
	_ = conn.SetDeadline(time.Now().Add(noiseHandshakeTTL))
	defer func() { _ = conn.SetDeadline(time.Time{}) }()

	var msg1 [64]byte
	if _, err := io.ReadFull(conn, msg1[:]); err != nil {
		return nil, fmt.Errorf("noise: read client hello: %w", err)
	}
	remoteEphem, err := ecdh.X25519().NewPublicKey(msg1[:32])
	if err != nil {
		return nil, fmt.Errorf("noise: invalid client ephemeral key: %w", err)
	}
	remoteStatic, err := ecdh.X25519().NewPublicKey(msg1[32:64])
	if err != nil {
		return nil, fmt.Errorf("noise: invalid client static key: %w", err)
	}
	if authorizePeer != nil {
		if err := authorizePeer(remoteStatic.Bytes()); err != nil {
			return nil, fmt.Errorf("noise: peer rejected: %w", err)
		}
	}

	ephemPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	msg2 := append(append([]byte(nil), ephemPriv.PublicKey().Bytes()...), local.publicKey.Bytes()...)
	if err := writeFull(conn, msg2); err != nil {
		return nil, fmt.Errorf("noise: write server hello: %w", err)
	}

	nc, err := deriveNoiseSession(conn, false, ephemPriv, local.privateKey, remoteEphem, remoteStatic, msg1[:], msg2, mode)
	if err != nil {
		return nil, err
	}

	initConfirm, err := nc.Recv()
	if err != nil || !bytes.Equal(initConfirm, []byte("MYCODE_NOISE_INIT_OK")) {
		return nil, errors.New("noise: initiator key confirmation failed")
	}
	if err := nc.Send([]byte("MYCODE_NOISE_RESP_OK")); err != nil {
		return nil, fmt.Errorf("noise: send responder confirm: %w", err)
	}
	return nc, nil
}

func deriveNoiseSession(
	conn net.Conn,
	isInitiator bool,
	localEphem, localStatic *ecdh.PrivateKey,
	remoteEphem, remoteStatic *ecdh.PublicKey,
	msg1, msg2 []byte,
	mode PeerTransportMode,
) (*NoiseConn, error) {
	// Triple DH (ee, es, se) provides forward secrecy + mutual static authentication.
	ee, err := localEphem.ECDH(remoteEphem)
	if err != nil {
		return nil, err
	}
	var es, se []byte
	if isInitiator {
		es, err = localEphem.ECDH(remoteStatic)
		if err != nil {
			return nil, err
		}
		se, err = localStatic.ECDH(remoteEphem)
		if err != nil {
			return nil, err
		}
	} else {
		es, err = localStatic.ECDH(remoteEphem)
		if err != nil {
			return nil, err
		}
		se, err = localEphem.ECDH(remoteStatic)
		if err != nil {
			return nil, err
		}
	}

	h := sha256.New()
	_, _ = h.Write([]byte(noiseProtocolName))
	_, _ = h.Write(msg1)
	_, _ = h.Write(msg2)
	transcript := h.Sum(nil)

	ikm := make([]byte, 0, len(ee)+len(es)+len(se))
	ikm = append(ikm, ee...)
	ikm = append(ikm, es...)
	ikm = append(ikm, se...)

	i2rKey, err := hkdf.Key(sha256.New, ikm, transcript, "mycode-noise-i2r", noiseKeySize)
	if err != nil {
		return nil, err
	}
	r2iKey, err := hkdf.Key(sha256.New, ikm, transcript, "mycode-noise-r2i", noiseKeySize)
	if err != nil {
		return nil, err
	}
	authBytes, err := hkdf.Key(sha256.New, ikm, transcript, "mycode-noise-authcode", 4)
	if err != nil {
		return nil, err
	}

	sendKey, recvKey := r2iKey, i2rKey
	if isInitiator {
		sendKey, recvKey = i2rKey, r2iKey
	}
	sendAEAD, err := chacha20poly1305.New(sendKey)
	if err != nil {
		return nil, err
	}
	recvAEAD, err := chacha20poly1305.New(recvKey)
	if err != nil {
		return nil, err
	}

	rawHex := strings.ToUpper(hex.EncodeToString(authBytes))
	authCode := rawHex[:4] + "-" + rawHex[4:]

	if mode == "" {
		mode = PeerTransportDirect
	}
	return &NoiseConn{
		raw:        conn,
		remotePub:  remoteStatic.Bytes(),
		authCode:   authCode,
		transport:  mode,
		sendAEAD:   sendAEAD,
		recvAEAD:   recvAEAD,
		handshakeH: transcript,
	}, nil
}

// PeerDialConfig configures direct-first P2P dialing with automatic Relay fallback.
type PeerDialConfig struct {
	DirectAddrs     []string // LAN or Tailscale host:port addresses tried first
	ExpectedPeerPub []byte   // Optional pinned remote X25519 static public key
	DirectTimeout   time.Duration
	RelayDial       func(ctx context.Context) (net.Conn, error)
}

// DialPeer attempts direct TCP connection(s) over LAN/Tailscale first and upgrades
// via Noise E2EE handshake. If every direct candidate fails and RelayDial is set,
// it transparently falls back to the Relay byte tunnel with the same Noise E2EE layer.
func DialPeer(ctx context.Context, local *DeviceIdentity, cfg PeerDialConfig) (*NoiseConn, error) {
	timeout := cfg.DirectTimeout
	if timeout <= 0 {
		timeout = 1500 * time.Millisecond
	}
	var lastErr error
	for _, addr := range cfg.DirectAddrs {
		addr = strings.TrimSpace(addr)
		if addr == "" {
			continue
		}
		dctx, cancel := context.WithTimeout(ctx, timeout)
		raw, err := (&net.Dialer{Timeout: timeout}).DialContext(dctx, "tcp", addr)
		cancel()
		if err != nil {
			lastErr = err
			continue
		}
		nc, err := HandshakeInitiator(raw, local, cfg.ExpectedPeerPub, PeerTransportDirect)
		if err != nil {
			_ = raw.Close()
			lastErr = err
			continue
		}
		return nc, nil
	}

	if cfg.RelayDial != nil {
		raw, err := cfg.RelayDial(ctx)
		if err != nil {
			if lastErr != nil {
				return nil, fmt.Errorf("noise: direct failed (%v) and relay failed: %w", lastErr, err)
			}
			return nil, fmt.Errorf("noise: relay dial failed: %w", err)
		}
		nc, err := HandshakeInitiator(raw, local, cfg.ExpectedPeerPub, PeerTransportRelay)
		if err != nil {
			_ = raw.Close()
			return nil, err
		}
		return nc, nil
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, errors.New("noise: no direct addresses or relay dialer configured")
}

func writeFull(w io.Writer, data []byte) error {
	for len(data) > 0 {
		n, err := w.Write(data)
		if err != nil {
			return err
		}
		data = data[n:]
	}
	return nil
}

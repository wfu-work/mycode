package sshremote

import (
	"context"
	"fmt"
	"net"
	"os/exec"
	"sync"
	"time"
)

// TunnelStatus describes the live state of a supervised SSH local-forward tunnel.
type TunnelStatus struct {
	ServerID   string    `json:"server_id"`
	Running    bool      `json:"running"`
	LocalPort  int       `json:"local_port"`
	RemotePort int       `json:"remote_port"`
	LocalURL   string    `json:"local_url,omitempty"`
	LastError  string    `json:"last_error,omitempty"`
	StartedAt  time.Time `json:"started_at,omitempty"`
}

type activeTunnel struct {
	status TunnelStatus
	cancel context.CancelFunc
	done   chan struct{}
}

// TunnelManager supervises `ssh -N -L 127.0.0.1:<local>:127.0.0.1:<remote>`
// port-forwarding processes keyed by Server.ID.
type TunnelManager struct {
	mu      sync.Mutex
	tunnels map[string]*activeTunnel

	// Optional hook for tests to override ssh process launch.
	startProcess func(ctx context.Context, args []string) (wait func() error, err error)
}

// NewTunnelManager returns a ready TunnelManager.
func NewTunnelManager() *TunnelManager {
	return &TunnelManager{
		tunnels: make(map[string]*activeTunnel),
	}
}

// BuildTunnelArgs returns the hardened ssh argv for local port forwarding.
func BuildTunnelArgs(srv Server, localPort int) ([]string, error) {
	norm := srv.Normalized()
	if err := norm.Validate(); err != nil {
		return nil, err
	}
	if localPort <= 0 || localPort > 65535 {
		return nil, fmt.Errorf("sshremote: invalid local forward port %d", localPort)
	}
	forwardSpec := fmt.Sprintf("127.0.0.1:%d:127.0.0.1:%d", localPort, norm.RemotePort)
	baseArgs, err := norm.BuildSSHArgs()
	if err != nil {
		return nil, err
	}
	// Insert -N, ExitOnForwardFailure=yes, and -L before `-- <target>`.
	dashIdx := len(baseArgs) - 2
	out := make([]string, 0, len(baseArgs)+5)
	out = append(out, baseArgs[:dashIdx]...)
	out = append(out, "-N", "-o", "ExitOnForwardFailure=yes", "-L", forwardSpec)
	out = append(out, baseArgs[dashIdx:]...)
	return out, nil
}

// Start opens a supervised local-forward tunnel for srv. When localPort == 0,
// an unused loopback port is selected automatically.
func (m *TunnelManager) Start(parentCtx context.Context, srv Server, localPort int) (TunnelStatus, error) {
	norm := srv.Normalized()
	if err := norm.Validate(); err != nil {
		return TunnelStatus{}, err
	}
	if norm.ID == "" {
		norm.ID = "ssh-" + sanitizeServerID(norm.Host)
	}
	if localPort == 0 {
		p, err := allocateLocalPort()
		if err != nil {
			return TunnelStatus{}, fmt.Errorf("sshremote: allocate local port: %w", err)
		}
		localPort = p
	}
	args, err := BuildTunnelArgs(norm, localPort)
	if err != nil {
		return TunnelStatus{}, err
	}

	m.Stop(norm.ID)

	ctx, cancel := context.WithCancel(parentCtx)
	starter := m.startProcess
	if starter == nil {
		starter = defaultStartTunnelProcess
	}
	waitFn, err := starter(ctx, args)
	if err != nil {
		cancel()
		return TunnelStatus{ServerID: norm.ID, LastError: err.Error()}, err
	}

	st := TunnelStatus{
		ServerID:   norm.ID,
		Running:    true,
		LocalPort:  localPort,
		RemotePort: norm.RemotePort,
		LocalURL:   fmt.Sprintf("http://127.0.0.1:%d", localPort),
		StartedAt:  time.Now().UTC(),
	}
	entry := &activeTunnel{
		status: st,
		cancel: cancel,
		done:   make(chan struct{}),
	}

	m.mu.Lock()
	if m.tunnels == nil {
		m.tunnels = make(map[string]*activeTunnel)
	}
	m.tunnels[norm.ID] = entry
	m.mu.Unlock()

	go func() {
		defer close(entry.done)
		waitErr := waitFn()
		m.mu.Lock()
		if m.tunnels[norm.ID] == entry {
			entry.status.Running = false
			if waitErr != nil && ctx.Err() == nil {
				entry.status.LastError = waitErr.Error()
			}
		}
		m.mu.Unlock()
	}()

	return st, nil
}

// Stop terminates an active tunnel for serverID and waits briefly for cleanup.
func (m *TunnelManager) Stop(serverID string) {
	m.mu.Lock()
	entry, ok := m.tunnels[serverID]
	if ok {
		delete(m.tunnels, serverID)
	}
	m.mu.Unlock()
	if !ok || entry == nil {
		return
	}
	entry.cancel()
	select {
	case <-entry.done:
	case <-time.After(2 * time.Second):
	}
}

// StopAll terminates all active tunnels.
func (m *TunnelManager) StopAll() {
	m.mu.Lock()
	ids := make([]string, 0, len(m.tunnels))
	for id := range m.tunnels {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	for _, id := range ids {
		m.Stop(id)
	}
}

// Status returns the current TunnelStatus for serverID.
func (m *TunnelManager) Status(serverID string) TunnelStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	if entry, ok := m.tunnels[serverID]; ok && entry != nil {
		return entry.status
	}
	return TunnelStatus{ServerID: serverID}
}

func defaultStartTunnelProcess(ctx context.Context, args []string) (func() error, error) {
	cmd := exec.CommandContext(ctx, "ssh", args...)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return cmd.Wait, nil
}

func allocateLocalPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	addr, ok := ln.Addr().(*net.TCPAddr)
	if !ok || addr.Port <= 0 {
		return 0, fmt.Errorf("unexpected tcp addr %v", ln.Addr())
	}
	return addr.Port, nil
}

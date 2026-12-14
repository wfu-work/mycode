package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// TunnelStatus describes the live state of one supervised SSH local-forward rule.
type TunnelStatus struct {
	HostID     string    `json:"host_id"`
	RuleID     string    `json:"rule_id"`
	Label      string    `json:"label"`
	Running    bool      `json:"running"`
	LocalPort  int       `json:"local_port"`
	RemoteHost string    `json:"remote_host"`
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

// TunnelManager supervises multiple concurrent `ssh -N -L` encrypted local port forwards.
type TunnelManager struct {
	mu      sync.Mutex
	tunnels map[string]*activeTunnel

	// Optional hook for tests to override ssh process launch.
	startProcess func(ctx context.Context, args []string) (wait func() error, err error)
}

func NewTunnelManager() *TunnelManager {
	return &TunnelManager{
		tunnels: make(map[string]*activeTunnel),
	}
}

func tunnelKey(hostID, ruleID string) string {
	return hostID + ":" + ruleID
}

// BuildTunnelArgs builds hardened OpenSSH arguments for local port forwarding.
func BuildTunnelArgs(host HostEntry, rule PortForwardRule, localPort int) ([]string, error) {
	normHost := host.Normalized()
	if err := normHost.Validate(); err != nil {
		return nil, err
	}
	normRule := rule.Normalized()
	if err := normRule.Validate(); err != nil {
		return nil, err
	}
	if localPort <= 0 || localPort > 65535 {
		return nil, fmt.Errorf("ssh-remote: invalid local forward port %d", localPort)
	}
	forwardSpec := fmt.Sprintf("127.0.0.1:%d:%s:%d", localPort, normRule.RemoteHost, normRule.RemotePort)
	baseArgs, err := normHost.BuildSSHArgs()
	if err != nil {
		return nil, err
	}
	// baseArgs always ends with "--", target. Insert -N, ExitOnForwardFailure, and -L before "--".
	dashIdx := len(baseArgs) - 2
	out := make([]string, 0, len(baseArgs)+5)
	out = append(out, baseArgs[:dashIdx]...)
	out = append(out, "-N", "-o", "ExitOnForwardFailure=yes", "-L", forwardSpec)
	out = append(out, baseArgs[dashIdx:]...)
	return out, nil
}

// Start opens a supervised encrypted local-forward tunnel for (host, rule).
// When rule.LocalPort == 0, an unused loopback port is allocated automatically.
func (m *TunnelManager) Start(parentCtx context.Context, host HostEntry, rule PortForwardRule) (TunnelStatus, error) {
	normHost := host.Normalized()
	if err := normHost.Validate(); err != nil {
		return TunnelStatus{}, err
	}
	normRule := rule.Normalized()
	if err := normRule.Validate(); err != nil {
		return TunnelStatus{}, err
	}
	localPort := normRule.LocalPort
	if localPort == 0 {
		p, err := allocateLocalPort()
		if err != nil {
			return TunnelStatus{}, fmt.Errorf("ssh-remote: allocate local port: %w", err)
		}
		localPort = p
	}
	args, err := BuildTunnelArgs(normHost, normRule, localPort)
	if err != nil {
		return TunnelStatus{}, err
	}

	key := tunnelKey(normHost.ID, normRule.ID)
	m.Stop(normHost.ID, normRule.ID)

	ctx, cancel := context.WithCancel(parentCtx)
	starter := m.startProcess
	if starter == nil {
		starter = defaultStartTunnelProcess
	}
	waitFn, err := starter(ctx, args)
	if err != nil {
		cancel()
		return TunnelStatus{
			HostID:     normHost.ID,
			RuleID:     normRule.ID,
			Label:      normRule.Label,
			RemoteHost: normRule.RemoteHost,
			RemotePort: normRule.RemotePort,
			LastError:  err.Error(),
		}, err
	}

	st := TunnelStatus{
		HostID:     normHost.ID,
		RuleID:     normRule.ID,
		Label:      normRule.Label,
		Running:    true,
		LocalPort:  localPort,
		RemoteHost: normRule.RemoteHost,
		RemotePort: normRule.RemotePort,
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
	m.tunnels[key] = entry
	m.mu.Unlock()

	go func() {
		defer close(entry.done)
		waitErr := waitFn()
		m.mu.Lock()
		if m.tunnels[key] == entry {
			entry.status.Running = false
			if waitErr != nil && ctx.Err() == nil {
				entry.status.LastError = compactErrorLine(waitErr.Error())
			}
		}
		m.mu.Unlock()
	}()

	return st, nil
}

// Stop terminates one tunnel rule and waits briefly for cleanup.
func (m *TunnelManager) Stop(hostID, ruleID string) {
	key := tunnelKey(hostID, ruleID)
	m.mu.Lock()
	entry, ok := m.tunnels[key]
	if ok {
		delete(m.tunnels, key)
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

// StopHost terminates all active tunnels belonging to hostID.
func (m *TunnelManager) StopHost(hostID string) {
	prefix := hostID + ":"
	m.mu.Lock()
	var keys []string
	for k := range m.tunnels {
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	m.mu.Unlock()
	for _, k := range keys {
		_, ruleID, _ := strings.Cut(k, ":")
		m.Stop(hostID, ruleID)
	}
}

// StopAll terminates every active tunnel managed by m.
func (m *TunnelManager) StopAll() {
	m.mu.Lock()
	keys := make([]string, 0, len(m.tunnels))
	for k := range m.tunnels {
		keys = append(keys, k)
	}
	m.mu.Unlock()
	for _, k := range keys {
		hostID, ruleID, _ := strings.Cut(k, ":")
		m.Stop(hostID, ruleID)
	}
}

// Status returns the current TunnelStatus for (hostID, ruleID).
func (m *TunnelManager) Status(hostID, ruleID string) TunnelStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	if entry, ok := m.tunnels[tunnelKey(hostID, ruleID)]; ok && entry != nil {
		return entry.status
	}
	return TunnelStatus{HostID: hostID, RuleID: ruleID}
}

// ActiveCount returns the total number of live tunnels across all hosts.
func (m *TunnelManager) ActiveCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, entry := range m.tunnels {
		if entry != nil && entry.status.Running {
			n++
		}
	}
	return n
}

// HostActiveCount returns the number of live tunnels for hostID.
func (m *TunnelManager) HostActiveCount(hostID string) int {
	prefix := hostID + ":"
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for k, entry := range m.tunnels {
		if strings.HasPrefix(k, prefix) && entry != nil && entry.status.Running {
			n++
		}
	}
	return n
}

// ListActive returns all currently running tunnels sorted stably by host and rule.
func (m *TunnelManager) ListActive() []TunnelStatus {
	m.mu.Lock()
	var out []TunnelStatus
	for _, entry := range m.tunnels {
		if entry != nil && entry.status.Running {
			out = append(out, entry.status)
		}
	}
	m.mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].HostID != out[j].HostID {
			return out[i].HostID < out[j].HostID
		}
		return out[i].RemotePort < out[j].RemotePort
	})
	return out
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

// TerminalLauncher abstracts launching a local terminal window for tests.
type TerminalLauncher func(host HostEntry, preferred string) (string, error)

// OpenLocalTerminal launches the user's preferred local terminal connected via SSH to host.
func OpenLocalTerminal(host HostEntry, preferred string) (string, error) {
	sshCmd, err := host.BuildInteractiveSSHCommand()
	if err != nil {
		return "", err
	}
	if runtime.GOOS != "darwin" {
		return sshCmd, fmt.Errorf("ssh-remote: auto terminal launch is currently supported on macOS; command copied: %s", sshCmd)
	}

	choice := strings.ToLower(strings.TrimSpace(preferred))
	if choice == "" || choice == "auto" {
		for _, cand := range []struct {
			id   string
			path string
		}{
			{"ghostty", "/Applications/Ghostty.app"},
			{"iterm", "/Applications/iTerm.app"},
			{"warp", "/Applications/Warp.app"},
			{"terminal", "/System/Applications/Utilities/Terminal.app"},
		} {
			if _, statErr := os.Stat(cand.path); statErr == nil {
				choice = cand.id
				break
			}
		}
	}
	if choice == "" {
		choice = "terminal"
	}

	switch choice {
	case "ghostty":
		cmd := exec.Command("open", "-na", "Ghostty", "--args", "-e", "sh", "-lc", sshCmd)
		if err := cmd.Start(); err != nil {
			return sshCmd, fmt.Errorf("ssh-remote: launch Ghostty: %w", err)
		}
		return "Ghostty", nil

	case "iterm":
		script := fmt.Sprintf(`tell application "iTerm"
	activate
	create window with default profile
	tell current session of current window
		write text "%s"
	end tell
end tell`, escapeAppleScriptString(sshCmd))
		if out, err := exec.Command("osascript", "-e", script).CombinedOutput(); err != nil {
			return sshCmd, fmt.Errorf("ssh-remote: launch iTerm2: %s", compactErrorLine(string(out)))
		}
		return "iTerm2", nil

	case "warp":
		tmpDir := os.TempDir()
		scriptPath := filepath.Join(tmpDir, fmt.Sprintf("mycode-ssh-%s-%d.command", sanitizeID(host.Name), time.Now().UnixNano()))
		content := fmt.Sprintf("#!/bin/sh\nrm -f %s\nexec %s\n", shellSingleQuote(scriptPath), sshCmd)
		if err := os.WriteFile(scriptPath, []byte(content), 0o700); err != nil {
			return sshCmd, fmt.Errorf("ssh-remote: prepare Warp script: %w", err)
		}
		if err := exec.Command("open", "-a", "Warp", scriptPath).Start(); err != nil {
			_ = os.Remove(scriptPath)
			return sshCmd, fmt.Errorf("ssh-remote: launch Warp: %w", err)
		}
		return "Warp", nil

	default:
		script := fmt.Sprintf(`tell application "Terminal"
	activate
	do script "%s"
end tell`, escapeAppleScriptString(sshCmd))
		if out, err := exec.Command("osascript", "-e", script).CombinedOutput(); err != nil {
			return sshCmd, fmt.Errorf("ssh-remote: launch Terminal: %s", compactErrorLine(string(out)))
		}
		return "Terminal", nil
	}
}

func escapeAppleScriptString(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return s
}

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

const (
	kvCollection  = "ssh_remote"
	kvStateKey    = "state_v1"
	maxAuditItems = 60
)

type kvClient interface {
	KVGet(ctx context.Context, collection, key string) ([]byte, int64, bool, error)
	KVPut(ctx context.Context, collection, key string, value []byte, expectedVer *int64, ttlSeconds int64) (int64, error)
}

// AuditEntry records one SSH remote development operation.
type AuditEntry struct {
	Timestamp time.Time `json:"timestamp"`
	Host      string    `json:"host"`
	Action    string    `json:"action"`
	Detail    string    `json:"detail"`
	Status    string    `json:"status"` // "ok" | "warn" | "error"
}

type persistedState struct {
	Hosts             []HostEntry `json:"hosts"`
	PreferredTerminal string      `json:"preferred_terminal,omitempty"`
	LocalServeBin     string      `json:"local_serve_bin,omitempty"`
	LegacyMigrated    bool        `json:"legacy_migrated,omitempty"`
}

// EngineSnapshot is an immutable snapshot used by UI rendering & RPC status queries.
type EngineSnapshot struct {
	LocalEnv          LocalSSHEnv            `json:"local_env"`
	Hosts             []HostEntry            `json:"hosts"`
	Probes            map[string]ProbeResult `json:"probes"`
	ServeLogs         map[string]string      `json:"serve_logs"`
	ActiveTunnels     []TunnelStatus         `json:"active_tunnels"`
	PreferredTerminal string                 `json:"preferred_terminal"`
	LocalServeBin     string                 `json:"local_serve_bin"`
	SelectedHostID    string                 `json:"selected_host_id"`
	DetailTab         int                    `json:"detail_tab"`
	ShowHostForm      bool                   `json:"show_host_form"`
	EditingHostID     string                 `json:"editing_host_id"`
	Audit             []AuditEntry           `json:"audit"`
}

type sshEngine struct {
	mu                sync.RWMutex
	kv                kvClient
	loaded            bool
	legacyMigrated    bool
	hosts             []HostEntry
	probes            map[string]ProbeResult
	serveLogs         map[string]string
	preferredTerminal string
	localServeBin     string
	localEnv          LocalSSHEnv
	lastEnvAt         time.Time
	audit             []AuditEntry

	// Transient UI state
	selectedHostID string
	detailTab      int // 0=Env Checkup, 1=Port Forwards, 2=mycode-serve
	showHostForm   bool
	editingHostID  string

	tunnels *TunnelManager

	// Injectable hooks for deterministic unit tests.
	runner          CommandRunner
	terminalLaunch  TerminalLauncher
	sshConfigPath   string
	legacyPrefsPath string
	discoverEnvFn   func(context.Context) LocalSSHEnv
}

func newSSHEngine() *sshEngine {
	return &sshEngine{
		probes:            make(map[string]ProbeResult),
		serveLogs:         make(map[string]string),
		preferredTerminal: "auto",
		tunnels:           NewTunnelManager(),
		runner:            defaultCommandRunner,
		terminalLaunch:    OpenLocalTerminal,
		legacyPrefsPath:   DefaultLegacyPrefsPath(),
		discoverEnvFn:     DiscoverLocalSSHEnv,
	}
}

func (e *sshEngine) AttachKV(c kvClient) {
	e.mu.Lock()
	e.kv = c
	e.mu.Unlock()
}

func (e *sshEngine) Close() {
	if e.tunnels != nil {
		e.tunnels.StopAll()
	}
}

func (e *sshEngine) recordAuditLocked(host, action, detail, status string) {
	if host == "" {
		host = "-"
	}
	e.audit = append([]AuditEntry{{
		Timestamp: time.Now().UTC(),
		Host:      host,
		Action:    action,
		Detail:    detail,
		Status:    status,
	}}, e.audit...)
	if len(e.audit) > maxAuditItems {
		e.audit = e.audit[:maxAuditItems]
	}
}

func (e *sshEngine) LoadPersisted(ctx context.Context) {
	e.mu.RLock()
	if e.loaded {
		e.mu.RUnlock()
		return
	}
	kv := e.kv
	legacyPath := e.legacyPrefsPath
	e.mu.RUnlock()

	var st persistedState
	hasKV := false
	if kv != nil {
		kvCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		raw, _, found, err := kv.KVGet(kvCtx, kvCollection, kvStateKey)
		cancel()
		if err == nil && found && len(raw) > 0 {
			if uerr := json.Unmarshal(raw, &st); uerr == nil {
				hasKV = true
			}
		}
	}

	e.mu.Lock()
	if e.loaded {
		e.mu.Unlock()
		return
	}
	if hasKV {
		for _, h := range st.Hosts {
			norm := h.Normalized()
			if norm.Validate() == nil {
				e.hosts = append(e.hosts, norm)
			}
		}
		if strings.TrimSpace(st.PreferredTerminal) != "" {
			e.preferredTerminal = strings.TrimSpace(st.PreferredTerminal)
		}
		e.localServeBin = strings.TrimSpace(st.LocalServeBin)
		e.legacyMigrated = st.LegacyMigrated
	}
	needMigrate := !e.legacyMigrated
	e.loaded = true
	if e.selectedHostID == "" && len(e.hosts) > 0 {
		e.selectedHostID = e.hosts[0].ID
	}
	e.mu.Unlock()

	if needMigrate {
		migrated := 0
		if legacyHosts, err := LoadLegacySSHServers(legacyPath); err == nil && len(legacyHosts) > 0 {
			e.mu.Lock()
			migrated = e.mergeHostsLocked(legacyHosts)
			e.legacyMigrated = true
			if migrated > 0 {
				e.recordAuditLocked("local", "migrate", fmt.Sprintf("migrated %d legacy SSH host(s) from preferences.json", migrated), "ok")
			}
			if e.selectedHostID == "" && len(e.hosts) > 0 {
				e.selectedHostID = e.hosts[0].ID
			}
			e.mu.Unlock()
		} else {
			e.mu.Lock()
			e.legacyMigrated = true
			e.mu.Unlock()
		}
		if migrated > 0 || hasKV {
			_ = e.savePersisted(ctx)
		}
	}
}

func (e *sshEngine) savePersisted(ctx context.Context) error {
	e.mu.RLock()
	kv := e.kv
	st := persistedState{
		Hosts:             append([]HostEntry(nil), e.hosts...),
		PreferredTerminal: e.preferredTerminal,
		LocalServeBin:     e.localServeBin,
		LegacyMigrated:    e.legacyMigrated,
	}
	e.mu.RUnlock()
	if kv == nil {
		return nil
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	kvCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	_, err = kv.KVPut(kvCtx, kvCollection, kvStateKey, raw, nil, 0)
	return err
}

func (e *sshEngine) RefreshLocalEnv(ctx context.Context, force bool) LocalSSHEnv {
	e.mu.RLock()
	if !force && !e.lastEnvAt.IsZero() && time.Since(e.lastEnvAt) < 10*time.Second {
		env := e.localEnv
		e.mu.RUnlock()
		return env
	}
	fn := e.discoverEnvFn
	e.mu.RUnlock()

	if fn == nil {
		fn = DiscoverLocalSSHEnv
	}
	env := fn(ctx)
	e.mu.Lock()
	e.localEnv = env
	e.lastEnvAt = time.Now()
	e.mu.Unlock()
	return env
}

func (e *sshEngine) Snapshot(ctx context.Context) EngineSnapshot {
	env := e.RefreshLocalEnv(ctx, false)
	e.mu.RLock()
	defer e.mu.RUnlock()

	hosts := make([]HostEntry, len(e.hosts))
	for i, h := range e.hosts {
		cp := h
		cp.Tunnels = append([]PortForwardRule(nil), h.Tunnels...)
		cp.Tags = append([]string(nil), h.Tags...)
		hosts[i] = cp
	}
	probes := make(map[string]ProbeResult, len(e.probes))
	for k, v := range e.probes {
		probes[k] = v
	}
	logs := make(map[string]string, len(e.serveLogs))
	for k, v := range e.serveLogs {
		logs[k] = v
	}
	sel := e.selectedHostID
	if sel != "" && e.findHostLocked(sel) == nil {
		sel = ""
	}
	if sel == "" && len(hosts) > 0 {
		sel = hosts[0].ID
	}
	return EngineSnapshot{
		LocalEnv:          env,
		Hosts:             hosts,
		Probes:            probes,
		ServeLogs:         logs,
		ActiveTunnels:     e.tunnels.ListActive(),
		PreferredTerminal: e.preferredTerminal,
		LocalServeBin:     e.localServeBin,
		SelectedHostID:    sel,
		DetailTab:         e.detailTab,
		ShowHostForm:      e.showHostForm,
		EditingHostID:     e.editingHostID,
		Audit:             append([]AuditEntry(nil), e.audit...),
	}
}

func (e *sshEngine) findHostLocked(id string) *HostEntry {
	for i := range e.hosts {
		if e.hosts[i].ID == id {
			return &e.hosts[i]
		}
	}
	return nil
}

func (e *sshEngine) findHostByQueryLocked(q string) *HostEntry {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return nil
	}
	for i := range e.hosts {
		if strings.EqualFold(e.hosts[i].ID, q) || strings.EqualFold(e.hosts[i].Name, q) || strings.EqualFold(e.hosts[i].Host, q) {
			return &e.hosts[i]
		}
	}
	for i := range e.hosts {
		if strings.Contains(strings.ToLower(e.hosts[i].Name), q) || strings.Contains(strings.ToLower(e.hosts[i].Host), q) {
			return &e.hosts[i]
		}
	}
	return nil
}

func (e *sshEngine) mergeHostsLocked(candidates []HostEntry) int {
	seenNameHost := make(map[string]bool, len(e.hosts))
	seenEndpoint := make(map[string]bool, len(e.hosts))
	seenID := make(map[string]bool, len(e.hosts))
	for _, h := range e.hosts {
		n := h.Normalized()
		seenNameHost[strings.ToLower(n.Name)+"|"+strings.ToLower(n.Host)] = true
		seenEndpoint[strings.ToLower(n.User)+"@"+strings.ToLower(n.Host)+":"+strconv.Itoa(n.Port)] = true
		seenID[n.ID] = true
	}
	added := 0
	for _, c := range candidates {
		n := c.Normalized()
		if n.Validate() != nil {
			continue
		}
		k1 := strings.ToLower(n.Name) + "|" + strings.ToLower(n.Host)
		k2 := strings.ToLower(n.User) + "@" + strings.ToLower(n.Host) + ":" + strconv.Itoa(n.Port)
		if seenNameHost[k1] || seenEndpoint[k2] {
			continue
		}
		if seenID[n.ID] {
			n.ID = fmt.Sprintf("%s-%d", n.ID, time.Now().UnixNano()%10000)
		}
		e.hosts = append(e.hosts, n)
		seenNameHost[k1] = true
		seenEndpoint[k2] = true
		seenID[n.ID] = true
		added++
	}
	return added
}

func (e *sshEngine) QuickAddHost(ctx context.Context, rawSpec string) (HostEntry, bool, error) {
	entry, err := ParseQuickSSHSpec(rawSpec)
	if err != nil {
		return HostEntry{}, false, err
	}
	e.mu.Lock()
	added := e.mergeHostsLocked([]HostEntry{entry})
	if added > 0 {
		e.selectedHostID = entry.ID
		e.recordAuditLocked(entry.Name, "add", entry.DisplayEndpoint(), "ok")
	}
	e.mu.Unlock()
	if added > 0 {
		_ = e.savePersisted(ctx)
		return entry, true, nil
	}
	return entry, false, nil
}

func (e *sshEngine) UpsertHost(ctx context.Context, entry HostEntry) (HostEntry, error) {
	norm := entry.Normalized()
	if err := norm.Validate(); err != nil {
		return HostEntry{}, err
	}
	e.mu.Lock()
	updated := false
	for i := range e.hosts {
		if e.hosts[i].ID == norm.ID {
			// Preserve existing port forward rules if caller did not overwrite them.
			if len(norm.Tunnels) == 0 && len(e.hosts[i].Tunnels) > 0 {
				norm.Tunnels = e.hosts[i].Tunnels
			}
			e.hosts[i] = norm
			updated = true
			e.recordAuditLocked(norm.Name, "edit", norm.DisplayEndpoint(), "ok")
			break
		}
	}
	if !updated {
		if e.findHostLocked(norm.ID) != nil {
			norm.ID = fmt.Sprintf("ssh-%s-%d", sanitizeID(norm.Name), time.Now().UnixNano()%100000)
		}
		e.hosts = append(e.hosts, norm)
		e.recordAuditLocked(norm.Name, "add", norm.DisplayEndpoint(), "ok")
	}
	e.selectedHostID = norm.ID
	e.showHostForm = false
	e.editingHostID = ""
	e.mu.Unlock()

	_ = e.savePersisted(ctx)
	return norm, nil
}

func (e *sshEngine) RemoveHost(ctx context.Context, hostID string) bool {
	e.tunnels.StopHost(hostID)
	e.mu.Lock()
	var removedName string
	next := make([]HostEntry, 0, len(e.hosts))
	for _, h := range e.hosts {
		if h.ID == hostID {
			removedName = h.Name
			continue
		}
		next = append(next, h)
	}
	if removedName == "" {
		e.mu.Unlock()
		return false
	}
	e.hosts = next
	delete(e.probes, hostID)
	delete(e.serveLogs, hostID)
	if e.selectedHostID == hostID {
		e.selectedHostID = ""
		if len(e.hosts) > 0 {
			e.selectedHostID = e.hosts[0].ID
		}
	}
	if e.editingHostID == hostID {
		e.editingHostID = ""
		e.showHostForm = false
	}
	e.recordAuditLocked(removedName, "remove", "host removed and tunnels stopped", "ok")
	e.mu.Unlock()

	_ = e.savePersisted(ctx)
	return true
}

func (e *sshEngine) ImportSSHConfig(ctx context.Context) (int, int, error) {
	e.mu.RLock()
	cfgPath := e.sshConfigPath
	e.mu.RUnlock()

	if strings.TrimSpace(cfgPath) == "" {
		var err error
		cfgPath, err = DefaultSSHConfigPath()
		if err != nil {
			return 0, 0, err
		}
	}
	parsed, err := ParseSSHConfig(cfgPath)
	if err != nil {
		return 0, 0, err
	}
	e.mu.Lock()
	added := e.mergeHostsLocked(parsed)
	if added > 0 && e.selectedHostID == "" && len(e.hosts) > 0 {
		e.selectedHostID = e.hosts[0].ID
	}
	e.recordAuditLocked("~/.ssh/config", "import", fmt.Sprintf("imported %d new host(s) from %d total", added, len(parsed)), "ok")
	e.mu.Unlock()

	if added > 0 {
		_ = e.savePersisted(ctx)
	}
	e.RefreshLocalEnv(ctx, true)
	return added, len(parsed), nil
}

func (e *sshEngine) ProbeHost(ctx context.Context, hostID string) (ProbeResult, error) {
	e.mu.RLock()
	h := e.findHostLocked(hostID)
	if h == nil {
		e.mu.RUnlock()
		return ProbeResult{}, fmt.Errorf("ssh-remote: host %q not found", hostID)
	}
	hostCopy := *h
	runner := e.runner
	e.mu.RUnlock()

	probeCtx, cancel := context.WithTimeout(ctx, 14*time.Second)
	defer cancel()
	res := ProbeRemoteHost(probeCtx, hostCopy, runner)

	e.mu.Lock()
	e.probes[hostCopy.ID] = res
	e.selectedHostID = hostCopy.ID
	if res.Reachable {
		e.recordAuditLocked(hostCopy.Name, "probe", fmt.Sprintf("%s/%s · %dms · %d tools", res.OS, res.Arch, res.LatencyMs, countInstalledTools(res.Tools)), "ok")
	} else {
		e.recordAuditLocked(hostCopy.Name, "probe", res.Error, "error")
	}
	e.mu.Unlock()
	return res, nil
}

func (e *sshEngine) AddPortForward(ctx context.Context, hostID string, rule PortForwardRule) (PortForwardRule, error) {
	norm := rule.Normalized()
	if err := norm.Validate(); err != nil {
		return PortForwardRule{}, err
	}
	e.mu.Lock()
	h := e.findHostLocked(hostID)
	if h == nil {
		e.mu.Unlock()
		return PortForwardRule{}, fmt.Errorf("ssh-remote: host %q not found", hostID)
	}
	for _, existing := range h.Tunnels {
		if existing.ID == norm.ID {
			norm.ID = fmt.Sprintf("pf-%d-%d", norm.RemotePort, time.Now().UnixNano()%10000)
			break
		}
	}
	h.Tunnels = append(h.Tunnels, norm)
	hostName := h.Name
	e.recordAuditLocked(hostName, "tunnel_add", fmt.Sprintf("%s (:%d -> %s:%d)", norm.Label, norm.LocalPort, norm.RemoteHost, norm.RemotePort), "ok")
	e.mu.Unlock()

	_ = e.savePersisted(ctx)
	return norm, nil
}

func (e *sshEngine) RemovePortForward(ctx context.Context, hostID, ruleID string) bool {
	e.tunnels.Stop(hostID, ruleID)
	e.mu.Lock()
	h := e.findHostLocked(hostID)
	if h == nil {
		e.mu.Unlock()
		return false
	}
	found := false
	next := make([]PortForwardRule, 0, len(h.Tunnels))
	for _, r := range h.Tunnels {
		if r.ID == ruleID {
			found = true
			continue
		}
		next = append(next, r)
	}
	if !found {
		e.mu.Unlock()
		return false
	}
	h.Tunnels = next
	e.recordAuditLocked(h.Name, "tunnel_rm", ruleID, "ok")
	e.mu.Unlock()

	_ = e.savePersisted(ctx)
	return true
}

func (e *sshEngine) TogglePortForward(ctx context.Context, hostID, ruleID string) (TunnelStatus, bool, error) {
	if st := e.tunnels.Status(hostID, ruleID); st.Running {
		e.tunnels.Stop(hostID, ruleID)
		e.mu.Lock()
		name := hostID
		if h := e.findHostLocked(hostID); h != nil {
			name = h.Name
		}
		e.recordAuditLocked(name, "tunnel_stop", fmt.Sprintf("%s (:%d)", st.Label, st.LocalPort), "ok")
		e.mu.Unlock()
		return TunnelStatus{HostID: hostID, RuleID: ruleID, Running: false}, false, nil
	}

	e.mu.RLock()
	h := e.findHostLocked(hostID)
	if h == nil {
		e.mu.RUnlock()
		return TunnelStatus{}, false, fmt.Errorf("ssh-remote: host %q not found", hostID)
	}
	hostCopy := *h
	var rule *PortForwardRule
	for i := range h.Tunnels {
		if h.Tunnels[i].ID == ruleID {
			cp := h.Tunnels[i]
			rule = &cp
			break
		}
	}
	e.mu.RUnlock()
	if rule == nil {
		return TunnelStatus{}, false, fmt.Errorf("ssh-remote: port forward rule %q not found", ruleID)
	}

	st, err := e.tunnels.Start(context.Background(), hostCopy, *rule)
	e.mu.Lock()
	if err != nil {
		e.recordAuditLocked(hostCopy.Name, "tunnel_start", err.Error(), "error")
	} else {
		e.recordAuditLocked(hostCopy.Name, "tunnel_start", fmt.Sprintf("%s -> %s", rule.Label, st.LocalURL), "ok")
	}
	e.mu.Unlock()
	return st, err == nil, err
}

// EnsureAndStartServeTunnel creates (if absent) and starts a port forward targeting host.RemoteServePort.
func (e *sshEngine) EnsureAndStartServeTunnel(ctx context.Context, hostID string) (TunnelStatus, error) {
	e.mu.Lock()
	h := e.findHostLocked(hostID)
	if h == nil {
		e.mu.Unlock()
		return TunnelStatus{}, fmt.Errorf("ssh-remote: host %q not found", hostID)
	}
	servePort := h.Normalized().RemoteServePort
	ruleID := ""
	for _, r := range h.Tunnels {
		if r.RemotePort == servePort && (r.RemoteHost == "" || r.RemoteHost == defaultRemoteTarget) {
			ruleID = r.ID
			break
		}
	}
	created := false
	if ruleID == "" {
		rule := PortForwardRule{
			ID:         "pf-serve",
			Label:      "MyCode Serve",
			LocalPort:  0,
			RemoteHost: defaultRemoteTarget,
			RemotePort: servePort,
		}
		h.Tunnels = append(h.Tunnels, rule)
		ruleID = rule.ID
		created = true
	}
	e.mu.Unlock()
	if created {
		_ = e.savePersisted(ctx)
	}
	if st := e.tunnels.Status(hostID, ruleID); st.Running {
		return st, nil
	}
	st, _, err := e.TogglePortForward(ctx, hostID, ruleID)
	return st, err
}

func (e *sshEngine) DeployServe(ctx context.Context, hostID, overrideBin string) (DeployResult, error) {
	e.mu.RLock()
	h := e.findHostLocked(hostID)
	if h == nil {
		e.mu.RUnlock()
		return DeployResult{}, fmt.Errorf("ssh-remote: host %q not found", hostID)
	}
	hostCopy := *h
	runner := e.runner
	binPath := strings.TrimSpace(overrideBin)
	if binPath == "" {
		binPath = e.localServeBin
	}
	e.mu.RUnlock()

	depCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	res, err := DeployMyCodeServe(depCtx, hostCopy, binPath, runner)

	e.mu.Lock()
	if res.Probe.CheckedAt.IsZero() == false {
		e.probes[hostCopy.ID] = res.Probe
	}
	if err != nil {
		e.recordAuditLocked(hostCopy.Name, "deploy", err.Error(), "error")
	} else if res.Uploaded {
		e.recordAuditLocked(hostCopy.Name, "deploy", fmt.Sprintf("uploaded mycode-serve (%s)", shortSHA(res.LocalSHA256)), "ok")
	} else {
		e.recordAuditLocked(hostCopy.Name, "deploy", fmt.Sprintf("up-to-date (%s)", shortSHA(res.LocalSHA256)), "ok")
	}
	e.mu.Unlock()
	return res, err
}

func (e *sshEngine) StartServe(ctx context.Context, hostID string) (int, error) {
	e.mu.RLock()
	h := e.findHostLocked(hostID)
	if h == nil {
		e.mu.RUnlock()
		return 0, fmt.Errorf("ssh-remote: host %q not found", hostID)
	}
	hostCopy := *h
	runner := e.runner
	e.mu.RUnlock()

	runCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	pid, err := StartRemoteServe(runCtx, hostCopy, runner)
	e.mu.Lock()
	if err != nil {
		e.recordAuditLocked(hostCopy.Name, "serve_start", err.Error(), "error")
	} else {
		p := e.probes[hostCopy.ID]
		p.ServeRunning = true
		p.ServePID = pid
		e.probes[hostCopy.ID] = p
		e.recordAuditLocked(hostCopy.Name, "serve_start", fmt.Sprintf("mycode-serve started (pid=%d, port=%d)", pid, hostCopy.Normalized().RemoteServePort), "ok")
	}
	e.mu.Unlock()
	return pid, err
}

func (e *sshEngine) StopServe(ctx context.Context, hostID string) error {
	e.mu.RLock()
	h := e.findHostLocked(hostID)
	if h == nil {
		e.mu.RUnlock()
		return fmt.Errorf("ssh-remote: host %q not found", hostID)
	}
	hostCopy := *h
	runner := e.runner
	e.mu.RUnlock()

	runCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	err := StopRemoteServe(runCtx, hostCopy, runner)
	e.mu.Lock()
	if err != nil {
		e.recordAuditLocked(hostCopy.Name, "serve_stop", err.Error(), "error")
	} else {
		p := e.probes[hostCopy.ID]
		p.ServeRunning = false
		p.ServePID = 0
		e.probes[hostCopy.ID] = p
		e.recordAuditLocked(hostCopy.Name, "serve_stop", "mycode-serve stopped", "ok")
	}
	e.mu.Unlock()
	return err
}

func (e *sshEngine) FetchServeLog(ctx context.Context, hostID string) (string, error) {
	e.mu.RLock()
	h := e.findHostLocked(hostID)
	if h == nil {
		e.mu.RUnlock()
		return "", fmt.Errorf("ssh-remote: host %q not found", hostID)
	}
	hostCopy := *h
	runner := e.runner
	e.mu.RUnlock()

	runCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	logText, err := FetchRemoteServeLog(runCtx, hostCopy, runner)
	if err == nil {
		e.mu.Lock()
		e.serveLogs[hostCopy.ID] = logText
		e.mu.Unlock()
	}
	return logText, err
}

func (e *sshEngine) OpenTerminal(hostID string) (string, string, error) {
	e.mu.RLock()
	h := e.findHostLocked(hostID)
	if h == nil {
		e.mu.RUnlock()
		return "", "", fmt.Errorf("ssh-remote: host %q not found", hostID)
	}
	hostCopy := *h
	pref := e.preferredTerminal
	launcher := e.terminalLaunch
	e.mu.RUnlock()

	sshCmd, cmdErr := hostCopy.BuildInteractiveSSHCommand()
	if cmdErr != nil {
		return "", "", cmdErr
	}
	if launcher == nil {
		launcher = OpenLocalTerminal
	}
	appName, err := launcher(hostCopy, pref)
	e.mu.Lock()
	if err != nil {
		e.recordAuditLocked(hostCopy.Name, "terminal", err.Error(), "warn")
	} else {
		e.recordAuditLocked(hostCopy.Name, "terminal", "opened in "+appName, "ok")
	}
	e.mu.Unlock()
	return appName, sshCmd, err
}

func (e *sshEngine) SetPreferredTerminal(ctx context.Context, term string) {
	term = strings.ToLower(strings.TrimSpace(term))
	if term == "" {
		term = "auto"
	}
	e.mu.Lock()
	e.preferredTerminal = term
	e.mu.Unlock()
	_ = e.savePersisted(ctx)
}

func (e *sshEngine) SetLocalServeBin(ctx context.Context, binPath string) {
	e.mu.Lock()
	e.localServeBin = strings.TrimSpace(binPath)
	e.mu.Unlock()
	_ = e.savePersisted(ctx)
}

func (e *sshEngine) ClearAudit() {
	e.mu.Lock()
	e.audit = nil
	e.mu.Unlock()
}

// SearchMentions backs the @ssh composer mention provider.
func (e *sshEngine) SearchMentions(query string, limit int) []sidecar.MentionItem {
	if limit <= 0 {
		limit = 10
	}
	q := strings.ToLower(strings.TrimSpace(query))

	e.mu.RLock()
	hosts := append([]HostEntry(nil), e.hosts...)
	probes := make(map[string]ProbeResult, len(e.probes))
	for k, v := range e.probes {
		probes[k] = v
	}
	e.mu.RUnlock()

	var items []sidecar.MentionItem
	for _, h := range hosts {
		if q != "" && !strings.Contains(strings.ToLower(h.Name), q) && !strings.Contains(strings.ToLower(h.Host), q) && !strings.Contains(strings.ToLower(h.Notes), q) {
			continue
		}
		badge := "SSH"
		if p, ok := probes[h.ID]; ok && p.Reachable && p.OS != "" {
			badge = p.OS + "/" + p.Arch
		}
		sub := h.DisplayEndpoint()
		if h.RemoteWorkDir != "" {
			sub += " · " + h.RemoteWorkDir
		}
		items = append(items, sidecar.MentionItem{
			ID:              h.ID,
			PluginID:        pluginID,
			Prefix:          "ssh",
			Token:           "@ssh:" + h.Name,
			Label:           h.Name,
			Subtitle:        sub,
			Badge:           badge,
			ContextMarkdown: e.buildMentionMarkdown(h, probes[h.ID]),
		})
		if len(items) >= limit {
			break
		}
	}
	return items
}

func (e *sshEngine) ResolveMention(id string) (*sidecar.MentionResolveResponse, error) {
	e.mu.RLock()
	h := e.findHostLocked(id)
	if h == nil {
		h = e.findHostByQueryLocked(id)
	}
	if h == nil {
		e.mu.RUnlock()
		return nil, fmt.Errorf("ssh-remote: host %q not found", id)
	}
	hostCopy := *h
	probe := e.probes[hostCopy.ID]
	e.mu.RUnlock()

	md := e.buildMentionMarkdown(hostCopy, probe)
	return &sidecar.MentionResolveResponse{
		Item: sidecar.MentionItem{
			ID:       hostCopy.ID,
			PluginID: pluginID,
			Prefix:   "ssh",
			Token:    "@ssh:" + hostCopy.Name,
			Label:    hostCopy.Name,
			Subtitle: hostCopy.DisplayEndpoint(),
		},
		ContextMarkdown: md,
	}, nil
}

func (e *sshEngine) buildMentionMarkdown(h HostEntry, probe ProbeResult) string {
	var b strings.Builder
	fmt.Fprintf(&b, "### SSH Remote Host: %s\n", h.Name)
	fmt.Fprintf(&b, "- **Endpoint**: `%s`\n", h.DisplayEndpoint())
	if h.ProxyJump != "" {
		fmt.Fprintf(&b, "- **ProxyJump**: `%s`\n", h.ProxyJump)
	}
	if h.RemoteWorkDir != "" {
		fmt.Fprintf(&b, "- **WorkDir**: `%s`\n", h.RemoteWorkDir)
	}
	if cmd, err := h.BuildInteractiveSSHCommand(); err == nil {
		fmt.Fprintf(&b, "- **SSH Command**: `%s`\n", cmd)
	}
	if probe.Reachable {
		fmt.Fprintf(&b, "- **Platform**: `%s/%s` (%d cores, latency %dms)\n", probe.OS, probe.Arch, probe.CPUCores, probe.LatencyMs)
		if probe.MemTotalMB > 0 {
			fmt.Fprintf(&b, "- **Memory**: %d / %d MB · **Disk**: %s\n", probe.MemUsedMB, probe.MemTotalMB, probe.DiskFree)
		}
		var tools []string
		for _, name := range probedToolNames {
			if ti, ok := probe.Tools[name]; ok && ti.Installed {
				if ti.Version != "" {
					tools = append(tools, name+" "+ti.Version)
				} else {
					tools = append(tools, name)
				}
			}
		}
		if len(tools) > 0 {
			fmt.Fprintf(&b, "- **Toolchain**: %s\n", strings.Join(tools, ", "))
		}
	}
	active := e.tunnels.ListActive()
	var hostTunnels []string
	for _, t := range active {
		if t.HostID == h.ID {
			hostTunnels = append(hostTunnels, fmt.Sprintf("%s (`%s` → `%s:%d`)", t.Label, t.LocalURL, t.RemoteHost, t.RemotePort))
		}
	}
	if len(hostTunnels) > 0 {
		fmt.Fprintf(&b, "- **Active Port Forwards**: %s\n", strings.Join(hostTunnels, "; "))
	}
	if h.Notes != "" {
		fmt.Fprintf(&b, "- **Notes**: %s\n", h.Notes)
	}
	return b.String()
}

func countInstalledTools(tools map[string]ToolInfo) int {
	n := 0
	for _, t := range tools {
		if t.Installed {
			n++
		}
	}
	return n
}

func shortSHA(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

func sortedToolInfos(tools map[string]ToolInfo) []ToolInfo {
	out := make([]ToolInfo, 0, len(probedToolNames))
	seen := make(map[string]bool, len(probedToolNames))
	for _, name := range probedToolNames {
		seen[name] = true
		if ti, ok := tools[name]; ok {
			out = append(out, ti)
		} else {
			out = append(out, ToolInfo{Name: name, Installed: false})
		}
	}
	var extras []string
	for name := range tools {
		if !seen[name] {
			extras = append(extras, name)
		}
	}
	sort.Strings(extras)
	for _, name := range extras {
		out = append(out, tools[name])
	}
	return out
}

func parseIntDefault(raw any, def int) int {
	switch v := raw.(type) {
	case float64:
		return int(v)
	case int:
		return v
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err == nil {
			return n
		}
	}
	return def
}

func strParam(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	s, _ := m[key].(string)
	return strings.TrimSpace(s)
}

func boolParam(m map[string]any, key string) bool {
	if m == nil {
		return false
	}
	b, _ := m[key].(bool)
	return b
}

func validateFormHost(form map[string]any, existingID string) (HostEntry, error) {
	host := strParam(form, "host_addr")
	if host == "" {
		return HostEntry{}, errors.New("ssh-remote: host address is required")
	}
	name := strParam(form, "host_name")
	if name == "" {
		name = host
	}
	port := parseIntDefault(form["host_port"], 22)
	if port <= 0 || port > 65535 {
		return HostEntry{}, fmt.Errorf("ssh-remote: invalid ssh port %d", port)
	}
	servePort := parseIntDefault(form["host_serve_port"], defaultServePort)
	if servePort <= 0 || servePort > 65535 {
		return HostEntry{}, fmt.Errorf("ssh-remote: invalid serve port %d", servePort)
	}
	id := existingID
	if id == "" {
		id = fmt.Sprintf("ssh-%s-%d", sanitizeID(name), time.Now().UnixNano()%100000)
	}
	authMode := "agent"
	if parseIntDefault(form["host_auth_idx"], 0) == 1 {
		authMode = "key"
	}
	entry := HostEntry{
		ID:              id,
		Name:            name,
		Host:            host,
		User:            strParam(form, "host_user"),
		Port:            port,
		Auth:            authMode,
		IdentityFile:    strParam(form, "host_identity"),
		ProxyJump:       strParam(form, "host_proxyjump"),
		ForwardAgent:    boolParam(form, "host_forward_agent"),
		RemoteWorkDir:   strParam(form, "host_workdir"),
		RemoteServeDir:  strParam(form, "host_servedir"),
		RemoteServePort: servePort,
		Notes:           strParam(form, "host_notes"),
		Source:          "manual",
	}.Normalized()
	if err := entry.Validate(); err != nil {
		return HostEntry{}, err
	}
	return entry, nil
}

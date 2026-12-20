// Package sidecar implements MyCode's cross-platform L2 out-of-process Sidecar
// plugin supervisor with JSON-Line JSON-RPC 2.0 over stdio, lazy activation,
// streaming notifications, permission-gated reverse host callbacks, process-group /
// Windows Job Object isolation, lease draining, exponential backoff restarts,
// crashloop circuit breaking, and ring-buffered log capture.
package sidecar

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
)

const (
	DefaultMaxLeases       = 32
	DefaultDrainTimeout    = 5 * time.Second
	DefaultReadinessTime   = 30 * time.Second
	DefaultInitialBackoff  = 1 * time.Second
	DefaultMaxBackoff      = 60 * time.Second
	DefaultStabilityWindow = 30 * time.Second
	DefaultCrashWindow     = 10 * time.Minute
	DefaultCrashThreshold  = 5
)

var (
	ErrProcessNotRunning = errors.New("sidecar: plugin process is not running")
	ErrProcessDraining   = errors.New("sidecar: plugin process is draining")
	ErrMaxLeasesReached  = errors.New("sidecar: max concurrent request leases reached")
	ErrCrashloopTripped  = errors.New("sidecar: plugin entered crashloop state")
	ErrPluginNotFound    = errors.New("sidecar: plugin not registered")
)

// ProcessSpec describes how to launch and authorize a single sidecar process.
type ProcessSpec struct {
	PluginID           string
	Command            string
	Args               []string
	Env                []string
	AllowedEnv         []string
	InheritHostEnv     bool
	WorkDir            string
	Manifest           plugin.Manifest
	GrantedPermissions []plugin.Permission
	ConfigPlain        map[string]any
	LazyActivation     bool
}

// Config configures Sidecar supervision timeouts, backoff, and callbacks.
type Config struct {
	MaxLeases        int
	DrainTimeout     time.Duration
	ReadinessTimeout time.Duration
	InitialBackoff   time.Duration
	MaxBackoff       time.Duration
	StabilityWindow  time.Duration
	CrashWindow      time.Duration
	CrashThreshold   int
	Callbacks        plugin.HostCallbacks
	OnStateChange    func(pluginID string, state plugin.PluginState, lastErr string)
	OnUIDelta        func(pluginID string, delta sdui.NodeDelta)
	HostEnvTransform func([]string) []string
}

func (c Config) withDefaults() Config {
	if c.MaxLeases <= 0 {
		c.MaxLeases = DefaultMaxLeases
	}
	if c.DrainTimeout <= 0 {
		c.DrainTimeout = DefaultDrainTimeout
	}
	if c.ReadinessTimeout <= 0 {
		c.ReadinessTimeout = DefaultReadinessTime
	}
	if c.InitialBackoff <= 0 {
		c.InitialBackoff = DefaultInitialBackoff
	}
	if c.MaxBackoff <= 0 {
		c.MaxBackoff = DefaultMaxBackoff
	}
	if c.MaxBackoff < c.InitialBackoff {
		c.MaxBackoff = c.InitialBackoff
	}
	if c.StabilityWindow <= 0 {
		c.StabilityWindow = DefaultStabilityWindow
	}
	if c.CrashWindow <= 0 {
		c.CrashWindow = DefaultCrashWindow
	}
	if c.CrashThreshold <= 0 {
		c.CrashThreshold = DefaultCrashThreshold
	}
	return c
}

// ViewRequest is passed to ui.render_view on the sidecar.
type ViewRequest = sdui.ViewRequest

// Process supervises one out-of-process Sidecar plugin instance.
type Process struct {
	spec ProcessSpec
	cfg  Config
	logs *LogBuffer

	startMu sync.Mutex

	mu           sync.RWMutex
	granted      map[plugin.Permission]bool
	configPlain  map[string]any
	state        plugin.PluginState
	proc         *managedProc
	conn         *rpcConn
	pid          int
	activeLeases int
	restarts     int
	lastError    string
	crashTimes   []time.Time
	avgLatencyMs float64
	latencyCount int64
	rssBytes     int64
	rssPID       int
	rssSampledAt time.Time
	sampledAt    time.Time

	stopping    bool
	drainWaiter chan struct{}
	stateCh     chan struct{}
	stopCh      chan struct{}
	doneCh      chan struct{}

	streamSeq atomic.Int64
}

// NewProcess constructs a supervised Process.
func NewProcess(spec ProcessSpec, cfg Config) *Process {
	cfg = cfg.withDefaults()
	granted := make(map[plugin.Permission]bool, len(spec.GrantedPermissions))
	for _, p := range spec.GrantedPermissions {
		granted[p] = true
	}
	cfgCopy := make(map[string]any, len(spec.ConfigPlain))
	for k, v := range spec.ConfigPlain {
		cfgCopy[k] = v
	}
	return &Process{
		spec:        spec,
		cfg:         cfg,
		logs:        NewLogBuffer(MaxLogLines),
		granted:     granted,
		configPlain: cfgCopy,
		state:       plugin.StateDisabled,
		stateCh:     make(chan struct{}),
	}
}

// PrepareLazy marks the process as enabled in StateSleeping until first demand.
func (p *Process) PrepareLazy() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state == plugin.StateDisabled {
		p.stopping = false
		p.setStateLocked(plugin.StateSleeping, "")
	}
}

// EnsureStarted wakes a StateSleeping process on demand and waits for any
// in-flight startup or restart (StateStarting) to settle before returning.
func (p *Process) EnsureStarted(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		p.mu.RLock()
		st := p.state
		waitCh := p.stateCh
		p.mu.RUnlock()

		switch st {
		case plugin.StateRunning:
			return nil
		case plugin.StateStarting:
			if waitCh == nil {
				return nil
			}
			select {
			case <-waitCh:
				continue
			case <-ctx.Done():
				return ctx.Err()
			}
		case plugin.StateSleeping:
			p.startMu.Lock()
			p.mu.RLock()
			cur := p.state
			p.mu.RUnlock()
			if cur != plugin.StateSleeping {
				p.startMu.Unlock()
				continue
			}
			err := p.startLocked(ctx)
			p.startMu.Unlock()
			return err
		default:
			return nil
		}
	}
}

// Start launches the sidecar process, verifies initial health readiness within
// ReadinessTimeout, and starts background crash supervision.
func (p *Process) Start(ctx context.Context) error {
	p.startMu.Lock()
	defer p.startMu.Unlock()
	return p.startLocked(ctx)
}

func (p *Process) startLocked(ctx context.Context) error {
	p.mu.Lock()
	if p.state == plugin.StateRunning || p.state == plugin.StateStarting {
		p.mu.Unlock()
		return nil
	}
	p.stopping = false
	p.crashTimes = nil
	p.lastError = ""
	p.stopCh = make(chan struct{})
	p.doneCh = make(chan struct{})
	p.setStateLocked(plugin.StateStarting, "")
	p.mu.Unlock()

	readinessCtx := ctx
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		readinessCtx, cancel = context.WithTimeout(ctx, p.cfg.ReadinessTimeout)
		defer cancel()
	}

	proc, conn, waitCh, err := p.spawnAndHandshake(readinessCtx)
	if err != nil {
		p.mu.Lock()
		p.setStateLocked(plugin.StateError, err.Error())
		close(p.doneCh)
		p.mu.Unlock()
		return err
	}

	p.mu.Lock()
	p.proc = proc
	p.conn = conn
	p.pid = proc.Process.Pid
	p.sampledAt = time.Now().UTC()
	p.setStateLocked(plugin.StateRunning, "")
	stopCh := p.stopCh
	doneCh := p.doneCh
	p.mu.Unlock()

	go p.superviseLoop(proc, conn, waitCh, stopCh, doneCh)
	return nil
}

// Stop gracefully drains in-flight leases and terminates the sidecar process group.
func (p *Process) Stop(ctx context.Context) error {
	p.startMu.Lock()
	defer p.startMu.Unlock()

	p.mu.Lock()
	if (p.state == plugin.StateDisabled || p.state == plugin.StateSleeping) && p.proc == nil && p.doneCh == nil {
		p.setStateLocked(plugin.StateDisabled, "")
		p.mu.Unlock()
		return nil
	}
	p.stopping = true
	if p.state == plugin.StateRunning || p.state == plugin.StateStarting {
		p.setStateLocked(plugin.StateDraining, "")
	}
	stopCh := p.stopCh
	doneCh := p.doneCh
	conn := p.conn
	p.mu.Unlock()

	drainCtx := ctx
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		drainCtx, cancel = context.WithTimeout(ctx, p.cfg.DrainTimeout)
		defer cancel()
	}
	_ = p.waitDrain(drainCtx)

	if conn != nil {
		_ = conn.Notify("plugin.shutdown", map[string]any{})
	}
	if stopCh != nil {
		select {
		case <-stopCh:
		default:
			close(stopCh)
		}
	}
	if doneCh != nil {
		select {
		case <-doneCh:
		case <-drainCtx.Done():
			p.mu.RLock()
			proc := p.proc
			p.mu.RUnlock()
			_ = proc.killGroup()
			<-doneCh
		}
	}

	p.mu.Lock()
	p.pid = 0
	p.rssBytes = 0
	p.rssPID = 0
	p.rssSampledAt = time.Time{}
	p.proc = nil
	p.conn = nil
	p.doneCh = nil
	p.stopCh = nil
	p.setStateLocked(plugin.StateDisabled, "")
	p.mu.Unlock()
	return nil
}

// UpdatePolicy updates granted permissions and non-secret config dynamically.
func (p *Process) UpdatePolicy(granted []plugin.Permission, cfgPlain map[string]any) {
	p.mu.Lock()
	g := make(map[plugin.Permission]bool, len(granted))
	for _, perm := range granted {
		g[perm] = true
	}
	p.granted = g
	c := make(map[string]any, len(cfgPlain))
	for k, v := range cfgPlain {
		c[k] = v
	}
	p.configPlain = c
	conn := p.conn
	p.mu.Unlock()

	if conn != nil {
		_ = conn.Notify("plugin.config_updated", map[string]any{"config": c})
	}
}

// AcquireLease wakes a sleeping process if needed and acquires a bounded concurrency lease.
func (p *Process) AcquireLease(ctx context.Context) (func(), *rpcConn, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if err := p.EnsureStarted(ctx); err != nil {
		return nil, nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	switch p.state {
	case plugin.StateDraining:
		return nil, nil, ErrProcessDraining
	case plugin.StateCrashloop:
		return nil, nil, ErrCrashloopTripped
	case plugin.StateRunning:
		// ok
	default:
		return nil, nil, ErrProcessNotRunning
	}
	if p.conn == nil {
		return nil, nil, ErrProcessNotRunning
	}
	if p.activeLeases >= p.cfg.MaxLeases {
		return nil, nil, fmt.Errorf("%w (cap=%d)", ErrMaxLeasesReached, p.cfg.MaxLeases)
	}
	p.activeLeases++
	conn := p.conn

	var once sync.Once
	release := func() {
		once.Do(func() {
			p.mu.Lock()
			if p.activeLeases > 0 {
				p.activeLeases--
			}
			if p.activeLeases == 0 && p.drainWaiter != nil {
				close(p.drainWaiter)
				p.drainWaiter = nil
			}
			p.mu.Unlock()
		})
	}
	return release, conn, nil
}

func (p *Process) waitDrain(ctx context.Context) error {
	for {
		p.mu.Lock()
		if p.activeLeases == 0 {
			p.mu.Unlock()
			return nil
		}
		if p.drainWaiter == nil {
			p.drainWaiter = make(chan struct{})
		}
		ch := p.drainWaiter
		p.mu.Unlock()

		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// State returns the current lifecycle state.
func (p *Process) State() plugin.PluginState {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.state
}

const rssSampleTTL = 2 * time.Second

// Metrics returns the latest sampled telemetry snapshot, refreshing live
// process RSS at most once per rssSampleTTL without holding the process lock.
func (p *Process) Metrics() plugin.PluginMetrics {
	p.mu.RLock()
	pid := p.pid
	state := p.state
	rssBytes := p.rssBytes
	needSample := pid > 0 && state == plugin.StateRunning &&
		(p.rssPID != pid || time.Since(p.rssSampledAt) >= rssSampleTTL)
	avgLat := p.avgLatencyMs
	leases := p.activeLeases
	restarts := p.restarts
	lastErr := p.lastError
	sampled := p.sampledAt
	p.mu.RUnlock()

	if needSample {
		measured := sampleProcessRSS(pid)
		now := time.Now().UTC()
		p.mu.Lock()
		if p.pid == pid && p.state == plugin.StateRunning {
			p.rssBytes = measured
			p.rssPID = pid
			p.rssSampledAt = now
			p.sampledAt = now
			rssBytes = measured
			sampled = now
		}
		p.mu.Unlock()
	} else if pid <= 0 || state != plugin.StateRunning {
		rssBytes = 0
	}

	if sampled.IsZero() {
		sampled = time.Now().UTC()
	}
	return plugin.PluginMetrics{
		PID:          pid,
		RSSBytes:     rssBytes,
		AvgLatencyMs: avgLat,
		ActiveLeases: leases,
		Restarts:     restarts,
		LastError:    lastErr,
		SampledAt:    sampled,
	}
}

// Logs returns the ring-buffered log entries.
func (p *Process) Logs(limit int) []plugin.LogEntry {
	return p.logs.Entries(limit)
}

// LogLines returns formatted log lines from the ring buffer.
func (p *Process) LogLines(limit int) []string {
	return p.logs.Lines(limit)
}

// Call invokes a JSON-RPC 2.0 method on the supervised sidecar under a concurrency lease.
func (p *Process) Call(ctx context.Context, method string, params any, resultOut any) error {
	release, conn, err := p.AcquireLease(ctx)
	if err != nil {
		return err
	}
	defer release()

	start := time.Now()
	err = conn.Call(ctx, method, params, resultOut)
	p.recordLatency(time.Since(start))
	return err
}

// CallStream invokes a streaming JSON-RPC method, delivering every correlated
// `stream_event` / `agent.event` payload frame to onFrame in order until the RPC finishes.
func (p *Process) CallStream(ctx context.Context, method string, params map[string]any, onFrame func(json.RawMessage) error) error {
	release, conn, err := p.AcquireLease(ctx)
	if err != nil {
		return err
	}
	defer release()

	streamID := fmt.Sprintf("s-%s-%d", p.spec.PluginID, p.streamSeq.Add(1))
	frameCh := make(chan json.RawMessage, 64)
	cancelCh := make(chan struct{})
	conn.RegisterStream(streamID, frameCh, cancelCh)
	defer func() {
		close(cancelCh)
		conn.UnregisterStream(streamID)
	}()

	reqParams := make(map[string]any, len(params)+1)
	for k, v := range params {
		reqParams[k] = v
	}
	reqParams["stream_id"] = streamID

	callDone := make(chan error, 1)
	go func() {
		callDone <- conn.Call(ctx, method, reqParams, nil)
	}()

	for {
		select {
		case <-ctx.Done():
			_ = conn.Notify("stream_cancel", map[string]any{"stream_id": streamID})
			return ctx.Err()
		case frame := <-frameCh:
			if onFrame != nil {
				if err := onFrame(frame); err != nil {
					_ = conn.Notify("stream_cancel", map[string]any{"stream_id": streamID})
					return err
				}
			}
		case callErr := <-callDone:
			// Drain any frames already queued before returning.
			for {
				select {
				case frame := <-frameCh:
					if onFrame != nil {
						if err := onFrame(frame); err != nil {
							return err
						}
					}
				default:
					return callErr
				}
			}
		}
	}
}

// Health pings plugin.health on the sidecar.
func (p *Process) Health(ctx context.Context) error {
	return p.Call(ctx, "plugin.health", map[string]any{}, nil)
}

// EvaluateHook dispatches a workspace.hook evaluation to workspace.hook.
func (p *Process) EvaluateHook(ctx context.Context, req plugin.HookRequest) (*plugin.HookDecision, error) {
	var dec plugin.HookDecision
	if err := p.Call(ctx, "workspace.hook", req, &dec); err != nil {
		return nil, err
	}
	return &dec, nil
}

// RenderView dispatches an SDUI render request to ui.render_view.
func (p *Process) RenderView(ctx context.Context, req ViewRequest) (*sdui.UIResponse, error) {
	var resp sdui.UIResponse
	if err := p.Call(ctx, "ui.render_view", req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// HandleUIEvent dispatches an SDUI interaction event to ui.handle_event.
func (p *Process) HandleUIEvent(ctx context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
	var resp sdui.UIResponse
	if err := p.Call(ctx, "ui.handle_event", ev, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// GetPatches fetches dynamic UI patches via ui.get_patches.
func (p *Process) GetPatches(ctx context.Context) ([]sdui.UIPatch, error) {
	var resp struct {
		Patches []sdui.UIPatch `json:"patches"`
	}
	if err := p.Call(ctx, "ui.get_patches", map[string]any{}, &resp); err != nil {
		return nil, err
	}
	return resp.Patches, nil
}

// RunCron executes a scheduled cron task on the sidecar.
func (p *Process) RunCron(ctx context.Context, taskName string) error {
	return p.Call(ctx, "task.cron", map[string]any{"name": taskName}, nil)
}

func (p *Process) spawnAndHandshake(ctx context.Context) (*managedProc, *rpcConn, <-chan error, error) {
	cmd := exec.Command(p.spec.Command, p.spec.Args...)
	if p.spec.WorkDir != "" {
		cmd.Dir = p.spec.WorkDir
	}
	hostEnv := os.Environ()
	if p.cfg.HostEnvTransform != nil {
		hostEnv = p.cfg.HostEnvTransform(hostEnv)
	}
	cmd.Env = BuildSanitizedEnv(hostEnv, p.spec)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, nil, nil, fmt.Errorf("sidecar: stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, nil, nil, fmt.Errorf("sidecar: stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, nil, nil, fmt.Errorf("sidecar: stderr pipe: %w", err)
	}

	proc := wrapCmd(cmd)
	if err := proc.startGroup(); err != nil {
		return nil, nil, nil, fmt.Errorf("sidecar: start %q: %w", p.spec.Command, err)
	}

	go func() {
		sc := bufio.NewScanner(stderr)
		sc.Buffer(make([]byte, 0, 16*1024), 256*1024)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line != "" {
				p.logs.Append("stderr", line)
			}
		}
	}()

	conn := newRPCConn(stdout, stdin, p.handleReverse, p.handleNotify, func(line string, parseErr error) {
		p.logs.Append("warn", fmt.Sprintf("invalid rpc line (%v): %s", parseErr, truncate(line, 200)))
	})

	waitCh := make(chan error, 1)
	go func() {
		err := proc.Wait()
		proc.releaseGroup()
		conn.Close()
		waitCh <- err
		close(waitCh)
	}()

	p.mu.RLock()
	cfgCopy := make(map[string]any, len(p.configPlain))
	for k, v := range p.configPlain {
		cfgCopy[k] = v
	}
	perms := make([]plugin.Permission, 0, len(p.granted))
	for perm, ok := range p.granted {
		if ok {
			perms = append(perms, perm)
		}
	}
	p.mu.RUnlock()

	// Send optional plugin.init (ignore MethodNotFound for minimal plugins), then require plugin.health.
	initErr := conn.Call(ctx, "plugin.init", map[string]any{
		"plugin_id":   p.spec.PluginID,
		"config":      cfgCopy,
		"permissions": perms,
		"work_dir":    p.spec.WorkDir,
	}, nil)
	if initErr != nil {
		var rpcErr *RPCError
		if !errors.As(initErr, &rpcErr) || rpcErr.Code != CodeMethodNotFound {
			_ = proc.killGroup()
			<-waitCh
			return nil, nil, nil, fmt.Errorf("sidecar: plugin.init handshake failed: %w", initErr)
		}
	}

	if err := conn.Call(ctx, "plugin.health", map[string]any{}, nil); err != nil {
		_ = proc.killGroup()
		<-waitCh
		return nil, nil, nil, fmt.Errorf("sidecar: plugin.health readiness failed: %w", err)
	}
	return proc, conn, waitCh, nil
}

func (p *Process) superviseLoop(proc *managedProc, conn *rpcConn, waitCh <-chan error, stopCh <-chan struct{}, doneCh chan struct{}) {
	defer close(doneCh)
	backoff := p.cfg.InitialBackoff
	startedAt := time.Now()

	for {
		select {
		case <-stopCh:
			proc.terminateGroup()
			select {
			case <-waitCh:
			case <-time.After(2 * time.Second):
				_ = proc.killGroup()
				<-waitCh
			}
			return

		case exitErr := <-waitCh:
			p.mu.Lock()
			stopping := p.stopping
			p.pid = 0
			p.rssBytes = 0
			p.rssPID = 0
			p.rssSampledAt = time.Time{}
			p.proc = nil
			p.conn = nil
			if stopping {
				p.mu.Unlock()
				return
			}
			now := time.Now()
			if now.Sub(startedAt) >= p.cfg.StabilityWindow {
				backoff = p.cfg.InitialBackoff
			}
			cutoff := now.Add(-p.cfg.CrashWindow)
			pruned := p.crashTimes[:0]
			for _, ts := range p.crashTimes {
				if ts.After(cutoff) {
					pruned = append(pruned, ts)
				}
			}
			p.crashTimes = append(pruned, now)
			p.restarts++
			errMsg := "process exited unexpectedly"
			if exitErr != nil {
				errMsg = exitErr.Error()
			}
			p.logs.Append("error", "sidecar exited: "+errMsg)

			if len(p.crashTimes) >= p.cfg.CrashThreshold {
				p.setStateLocked(plugin.StateCrashloop, fmt.Sprintf("crashloop (%d crashes within %s): %s", len(p.crashTimes), p.cfg.CrashWindow, errMsg))
				p.mu.Unlock()
				return
			}
			p.setStateLocked(plugin.StateStarting, errMsg)
			p.mu.Unlock()

			timer := time.NewTimer(backoff)
			select {
			case <-stopCh:
				timer.Stop()
				return
			case <-timer.C:
			}

			rctx, cancel := context.WithTimeout(context.Background(), p.cfg.ReadinessTimeout)
			nextProc, nextConn, nextWait, err := p.spawnAndHandshake(rctx)
			cancel()
			if err != nil {
				p.logs.Append("error", "sidecar restart failed: "+err.Error())
				// Feed failed restart back into crash accounting.
				waitCh = closedErrChan(err)
				backoff = min(backoff*2, p.cfg.MaxBackoff)
				continue
			}

			startedAt = time.Now()
			backoff = min(backoff*2, p.cfg.MaxBackoff)
			proc = nextProc
			conn = nextConn
			waitCh = nextWait

			p.mu.Lock()
			p.proc = proc
			p.conn = conn
			p.pid = proc.Process.Pid
			p.sampledAt = time.Now().UTC()
			p.setStateLocked(plugin.StateRunning, "")
			p.mu.Unlock()
		}
	}
}

func closedErrChan(err error) <-chan error {
	ch := make(chan error, 1)
	ch <- err
	close(ch)
	return ch
}

func (p *Process) handleNotify(method string, params json.RawMessage) {
	switch method {
	case "ui_delta":
		if p.cfg.OnUIDelta == nil {
			return
		}
		var delta sdui.NodeDelta
		if err := json.Unmarshal(params, &delta); err == nil && delta.TargetNodeID != "" {
			p.cfg.OnUIDelta(p.spec.PluginID, delta)
		}
	case "log":
		var entry struct {
			Level   string `json:"level"`
			Message string `json:"message"`
		}
		if err := json.Unmarshal(params, &entry); err == nil && entry.Message != "" {
			p.logs.Append(entry.Level, entry.Message)
		}
	}
}

func (p *Process) handleReverse(ctx context.Context, method string, params json.RawMessage) (any, *RPCError) {
	hasPerm := func(perm plugin.Permission) bool {
		p.mu.RLock()
		defer p.mu.RUnlock()
		return p.granted[perm]
	}

	switch method {
	case "host.log":
		var req struct {
			Level   string `json:"level"`
			Message string `json:"message"`
		}
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, &RPCError{Code: CodeInvalidParams, Message: err.Error()}
		}
		p.logs.Append(req.Level, req.Message)
		return map[string]any{"ok": true}, nil

	case "host.config.get":
		var req struct {
			Key string `json:"key"`
		}
		_ = json.Unmarshal(params, &req)
		p.mu.RLock()
		defer p.mu.RUnlock()
		if strings.TrimSpace(req.Key) == "" {
			cp := make(map[string]any, len(p.configPlain))
			for k, v := range p.configPlain {
				cp[k] = v
			}
			return cp, nil
		}
		return map[string]any{"value": p.configPlain[req.Key]}, nil

	case "host.kv.get":
		if !hasPerm(plugin.PermKVStorage) {
			return nil, &RPCError{Code: CodePermissionDenied, Message: "missing permission kv.storage"}
		}
		if p.cfg.Callbacks == nil {
			return nil, &RPCError{Code: CodeInternalError, Message: "host callbacks unavailable"}
		}
		var req struct {
			Collection string `json:"collection"`
			Key        string `json:"key"`
		}
		if err := json.Unmarshal(params, &req); err != nil || req.Collection == "" || req.Key == "" {
			return nil, &RPCError{Code: CodeInvalidParams, Message: "collection and key are required"}
		}
		val, ver, found, err := p.cfg.Callbacks.KVGet(ctx, p.spec.PluginID, req.Collection, req.Key)
		if err != nil {
			return nil, mapCallbackErr(err)
		}
		return map[string]any{"value": val, "version": ver, "found": found}, nil

	case "host.kv.put":
		if !hasPerm(plugin.PermKVStorage) {
			return nil, &RPCError{Code: CodePermissionDenied, Message: "missing permission kv.storage"}
		}
		if p.cfg.Callbacks == nil {
			return nil, &RPCError{Code: CodeInternalError, Message: "host callbacks unavailable"}
		}
		var req struct {
			Collection      string `json:"collection"`
			Key             string `json:"key"`
			Value           []byte `json:"value"`
			ExpectedVersion *int64 `json:"expected_version,omitempty"`
			TTLSeconds      int64  `json:"ttl_seconds,omitempty"`
		}
		if err := json.Unmarshal(params, &req); err != nil || req.Collection == "" || req.Key == "" {
			return nil, &RPCError{Code: CodeInvalidParams, Message: "collection and key are required"}
		}
		ver, err := p.cfg.Callbacks.KVPut(ctx, p.spec.PluginID, req.Collection, req.Key, req.Value, req.ExpectedVersion, time.Duration(req.TTLSeconds)*time.Second)
		if err != nil {
			return nil, mapCallbackErr(err)
		}
		return map[string]any{"version": ver}, nil

	case "host.kv.delete":
		if !hasPerm(plugin.PermKVStorage) {
			return nil, &RPCError{Code: CodePermissionDenied, Message: "missing permission kv.storage"}
		}
		if p.cfg.Callbacks == nil {
			return nil, &RPCError{Code: CodeInternalError, Message: "host callbacks unavailable"}
		}
		var req struct {
			Collection string `json:"collection"`
			Key        string `json:"key"`
		}
		if err := json.Unmarshal(params, &req); err != nil || req.Collection == "" || req.Key == "" {
			return nil, &RPCError{Code: CodeInvalidParams, Message: "collection and key are required"}
		}
		if err := p.cfg.Callbacks.KVDelete(ctx, p.spec.PluginID, req.Collection, req.Key); err != nil {
			return nil, mapCallbackErr(err)
		}
		return map[string]any{"ok": true}, nil

	case "host.notify":
		if !hasPerm(plugin.PermNotifySend) {
			return nil, &RPCError{Code: CodePermissionDenied, Message: "missing permission notify.send"}
		}
		if p.cfg.Callbacks == nil {
			return nil, &RPCError{Code: CodeInternalError, Message: "host callbacks unavailable"}
		}
		var req struct {
			Title string    `json:"title"`
			Body  string    `json:"body"`
			Tone  sdui.Tone `json:"tone,omitempty"`
		}
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, &RPCError{Code: CodeInvalidParams, Message: err.Error()}
		}
		if err := p.cfg.Callbacks.Notify(ctx, p.spec.PluginID, req.Title, req.Body, req.Tone); err != nil {
			return nil, mapCallbackErr(err)
		}
		return map[string]any{"ok": true}, nil

	case "host.workspace.info":
		if !hasPerm(plugin.PermWorkspaceRead) {
			return nil, &RPCError{Code: CodePermissionDenied, Message: "missing permission workspace.read"}
		}
		if p.cfg.Callbacks == nil {
			return nil, &RPCError{Code: CodeInternalError, Message: "host callbacks unavailable"}
		}
		snap, err := p.cfg.Callbacks.WorkspaceInfo(ctx, p.spec.PluginID)
		if err != nil {
			return nil, mapCallbackErr(err)
		}
		return snap, nil

	case "host.session.info":
		if !hasPerm(plugin.PermSessionRead) {
			return nil, &RPCError{Code: CodePermissionDenied, Message: "missing permission session.read"}
		}
		if p.cfg.Callbacks == nil {
			return nil, &RPCError{Code: CodeInternalError, Message: "host callbacks unavailable"}
		}
		var req struct {
			ThreadID string `json:"thread_id,omitempty"`
		}
		if len(params) > 0 {
			_ = json.Unmarshal(params, &req)
		}
		snap, err := p.cfg.Callbacks.SessionInfo(ctx, p.spec.PluginID, req.ThreadID)
		if err != nil {
			return nil, mapCallbackErr(err)
		}
		return snap, nil

	case "host.sessions.list":
		if !hasPerm(plugin.PermSessionRead) {
			return nil, &RPCError{Code: CodePermissionDenied, Message: "missing permission session.read"}
		}
		if p.cfg.Callbacks == nil {
			return nil, &RPCError{Code: CodeInternalError, Message: "host callbacks unavailable"}
		}
		snap, err := p.cfg.Callbacks.ListLiveSessions(ctx, p.spec.PluginID)
		if err != nil {
			return nil, mapCallbackErr(err)
		}
		return snap, nil

	case "host.workspace.read_file":
		if !hasPerm(plugin.PermWorkspaceRead) {
			return nil, &RPCError{Code: CodePermissionDenied, Message: "missing permission workspace.read"}
		}
		if p.cfg.Callbacks == nil {
			return nil, &RPCError{Code: CodeInternalError, Message: "host callbacks unavailable"}
		}
		var req struct {
			Root     string `json:"root"`
			RelPath  string `json:"rel_path"`
			MaxBytes int64  `json:"max_bytes,omitempty"`
		}
		if err := json.Unmarshal(params, &req); err != nil || req.Root == "" || req.RelPath == "" {
			return nil, &RPCError{Code: CodeInvalidParams, Message: "root and rel_path are required"}
		}
		data, err := p.cfg.Callbacks.ReadWorkspaceFile(ctx, p.spec.PluginID, req.Root, req.RelPath, req.MaxBytes)
		if err != nil {
			return nil, mapCallbackErr(err)
		}
		return map[string]any{"content": data, "data": data}, nil

	case "host.workspace.list_dir":
		if !hasPerm(plugin.PermWorkspaceRead) {
			return nil, &RPCError{Code: CodePermissionDenied, Message: "missing permission workspace.read"}
		}
		if p.cfg.Callbacks == nil {
			return nil, &RPCError{Code: CodeInternalError, Message: "host callbacks unavailable"}
		}
		var req struct {
			Root   string `json:"root"`
			RelDir string `json:"rel_dir,omitempty"`
		}
		if err := json.Unmarshal(params, &req); err != nil || strings.TrimSpace(req.Root) == "" {
			return nil, &RPCError{Code: CodeInvalidParams, Message: "root is required"}
		}
		entries, err := p.cfg.Callbacks.ListWorkspaceDir(ctx, p.spec.PluginID, req.Root, req.RelDir)
		if err != nil {
			return nil, mapCallbackErr(err)
		}
		return map[string]any{"entries": entries}, nil

	case "host.remote.view":
		callback, ok := p.cfg.Callbacks.(interface {
			RemoteView(context.Context, string, json.RawMessage) (json.RawMessage, error)
		})
		id := p.spec.PluginID
		if !ok || !((id == "mycode-mobile-sync" && hasPerm(plugin.PermRemoteBridge)) || (id == "mycode-remote-view" && hasPerm(plugin.PermScreenCapture))) {
			return nil, &RPCError{Code: CodePermissionDenied, Message: "remote view unavailable"}
		}
		result, err := callback.RemoteView(ctx, id, params)
		if err != nil {
			return nil, mapCallbackErr(err)
		}
		return result, nil

	case "host.remote.endpoint":
		if !hasPerm(plugin.PermRemoteBridge) {
			return nil, &RPCError{Code: CodePermissionDenied, Message: "missing permission remote.bridge"}
		}
		if p.cfg.Callbacks == nil {
			return nil, &RPCError{Code: CodeInternalError, Message: "host callbacks unavailable"}
		}
		ep, err := p.cfg.Callbacks.RemoteBridgeEndpoint(ctx, p.spec.PluginID)
		if err != nil {
			return nil, mapCallbackErr(err)
		}
		return ep, nil

	case "host.task.dispatch":
		if !hasPerm(plugin.PermCronTask) {
			return nil, &RPCError{Code: CodePermissionDenied, Message: "missing permission task.cron"}
		}
		if p.cfg.Callbacks == nil {
			return nil, &RPCError{Code: CodeInternalError, Message: "host callbacks unavailable"}
		}
		var req plugin.TaskDispatchRequest
		if err := json.Unmarshal(params, &req); err != nil || strings.TrimSpace(req.Prompt) == "" {
			return nil, &RPCError{Code: CodeInvalidParams, Message: "prompt is required"}
		}
		res, err := p.cfg.Callbacks.TaskDispatch(ctx, p.spec.PluginID, req)
		if err != nil {
			return nil, mapCallbackErr(err)
		}
		return res, nil

	default:
		return nil, &RPCError{Code: CodeMethodNotFound, Message: "unknown host callback: " + method}
	}
}

func mapCallbackErr(err error) *RPCError {
	switch {
	case errors.Is(err, plugin.ErrPermissionDenied):
		return &RPCError{Code: CodePermissionDenied, Message: err.Error()}
	case errors.Is(err, plugin.ErrConflict):
		return &RPCError{Code: CodeConflict, Message: err.Error()}
	case errors.Is(err, plugin.ErrNotFound):
		return &RPCError{Code: CodeNotFound, Message: err.Error()}
	case errors.Is(err, plugin.ErrInvalidInput):
		return &RPCError{Code: CodeInvalidParams, Message: err.Error()}
	default:
		return &RPCError{Code: CodeInternalError, Message: err.Error()}
	}
}

func (p *Process) setStateLocked(st plugin.PluginState, lastErr string) {
	prev := p.state
	p.state = st
	if lastErr != "" || st == plugin.StateRunning {
		p.lastError = lastErr
	}
	if prev != st {
		if p.stateCh != nil {
			close(p.stateCh)
		}
		p.stateCh = make(chan struct{})
	}
	cb := p.cfg.OnStateChange
	id := p.spec.PluginID
	if cb != nil && prev != st {
		go cb(id, st, lastErr)
	}
}

func (p *Process) recordLatency(d time.Duration) {
	ms := float64(d.Microseconds()) / 1000.0
	p.mu.Lock()
	p.latencyCount++
	if p.latencyCount == 1 {
		p.avgLatencyMs = ms
	} else {
		p.avgLatencyMs = p.avgLatencyMs*0.8 + ms*0.2
	}
	p.sampledAt = time.Now().UTC()
	p.mu.Unlock()
}

func truncate(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}

// Supervisor manages all out-of-process Sidecar plugin instances.
type Supervisor struct {
	cfg       Config
	mu        sync.RWMutex
	procs     map[string]*Process
	hostEnvMu sync.RWMutex
	hostEnvFn func([]string) []string
}

// NewSupervisor constructs a Sidecar Supervisor.
func NewSupervisor(cfg Config) *Supervisor {
	s := &Supervisor{
		cfg:       cfg.withDefaults(),
		procs:     make(map[string]*Process),
		hostEnvFn: cfg.HostEnvTransform,
	}
	s.cfg.HostEnvTransform = s.transformHostEnv
	return s
}

// SetHostEnvTransform updates the host environment transformer applied to
// subsequent sidecar spawns (e.g. when network proxy settings change).
func (s *Supervisor) SetHostEnvTransform(fn func([]string) []string) {
	if s == nil {
		return
	}
	s.hostEnvMu.Lock()
	s.hostEnvFn = fn
	s.hostEnvMu.Unlock()
}

func (s *Supervisor) transformHostEnv(base []string) []string {
	s.hostEnvMu.RLock()
	fn := s.hostEnvFn
	s.hostEnvMu.RUnlock()
	if fn != nil {
		return fn(base)
	}
	return base
}

// Start registers and immediately launches a sidecar plugin process.
func (s *Supervisor) Start(ctx context.Context, spec ProcessSpec) (*Process, error) {
	_ = s.Stop(ctx, spec.PluginID)
	proc := NewProcess(spec, s.cfg)
	if err := proc.Start(ctx); err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.procs[spec.PluginID] = proc
	s.mu.Unlock()
	return proc, nil
}

// RegisterLazy registers a sidecar in StateSleeping so it spawns on first use.
func (s *Supervisor) RegisterLazy(ctx context.Context, spec ProcessSpec) *Process {
	_ = s.Stop(ctx, spec.PluginID)
	spec.LazyActivation = true
	proc := NewProcess(spec, s.cfg)
	proc.PrepareLazy()
	s.mu.Lock()
	s.procs[spec.PluginID] = proc
	s.mu.Unlock()
	return proc
}

// Get returns a supervised process by plugin ID.
func (s *Supervisor) Get(pluginID string) (*Process, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p, ok := s.procs[pluginID]
	return p, ok
}

// UpdatePolicy updates permissions and config on an active/sleeping sidecar.
func (s *Supervisor) UpdatePolicy(pluginID string, granted []plugin.Permission, cfgPlain map[string]any) {
	if p, ok := s.Get(pluginID); ok {
		p.UpdatePolicy(granted, cfgPlain)
	}
}

// Stop gracefully drains and removes a supervised sidecar process.
func (s *Supervisor) Stop(ctx context.Context, pluginID string) error {
	s.mu.Lock()
	p, ok := s.procs[pluginID]
	delete(s.procs, pluginID)
	s.mu.Unlock()
	if !ok || p == nil {
		return nil
	}
	return p.Stop(ctx)
}

// StopAll gracefully stops all supervised sidecars.
func (s *Supervisor) StopAll(ctx context.Context) error {
	s.mu.Lock()
	list := make([]*Process, 0, len(s.procs))
	for id, p := range s.procs {
		list = append(list, p)
		delete(s.procs, id)
	}
	s.mu.Unlock()

	var firstErr error
	for _, p := range list {
		if err := p.Stop(ctx); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

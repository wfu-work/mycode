// Package wasm provides MyCode's pure-Go (CGO_ENABLED=0) L1 WebAssembly plugin
// sandbox built on github.com/tetratelabs/wazero with AOT compilation caching,
// 32 MiB memory cap, context-deadline termination, SSRF-guarded HTTP outbound,
// and permission-gated host imports.
package wasm

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"

	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
)

const (
	// DefaultMemoryLimitPages caps each Wasm plugin instance at 512 pages = 32 MiB.
	DefaultMemoryLimitPages uint32 = 512
	// DefaultCallTimeout bounds any single Wasm entrypoint invocation.
	DefaultCallTimeout = 2 * time.Second
	// HostModuleName is the import namespace exposed to Wasm guest plugins.
	HostModuleName = "mycode"

	// MaxHTTPResponseBytes caps outbound HTTP response bodies read by Wasm plugins.
	MaxHTTPResponseBytes int64 = 4 << 20
	// MaxLogMessageBytes caps individual host_log messages.
	MaxLogMessageBytes = 4096
)

// Negative host-function status codes returned to Wasm guests.
const (
	HostOK                  int32 = 0
	ErrCodePermissionDenied int32 = -1
	ErrCodeInvalidInput     int32 = -2
	ErrCodeNotFound         int32 = -3
	ErrCodeBufferTooSmall   int32 = -4
	ErrCodeHostBlocked      int32 = -5
	ErrCodeInternal         int32 = -6
	ErrCodeConflict         int32 = -7
)

var (
	ErrPluginNotLoaded  = errors.New("wasm: plugin not loaded")
	ErrFunctionNotFound = errors.New("wasm: exported function not found")
	ErrMemoryNotFound   = errors.New("wasm: guest module does not export linear memory")
	ErrGuestError       = errors.New("wasm: guest plugin returned error")
)

// Config configures the L1 Wasm Engine.
type Config struct {
	CacheDir          string
	MemoryLimitPages  uint32
	DefaultTimeout    time.Duration
	AllowPrivateHosts bool
	HTTPTransport     http.RoundTripper
	Callbacks         plugin.HostCallbacks
	OnLog             func(pluginID, level, msg string)
}

// PluginSpec describes a Wasm plugin to compile and host in the Engine.
type PluginSpec struct {
	PluginID           string
	WasmBytes          []byte
	GrantedPermissions []plugin.Permission
	AllowedHosts       []string
	ConfigPlain        map[string]any
	AllowPrivateHosts  *bool
}

// ViewRequest is passed to a plugin's render_ui_view entrypoint.
type ViewRequest struct {
	ViewID    string         `json:"view_id"`
	Kind      string         `json:"kind"` // "page" | "inspector" | "slot" | "settings"
	Route     string         `json:"route,omitempty"`
	PanelID   string         `json:"panel_id,omitempty"`
	SlotID    sdui.SlotID    `json:"slot_id,omitempty"`
	ContextID string         `json:"context_id,omitempty"`
	Params    map[string]any `json:"params,omitempty"`
}

type loadedPlugin struct {
	id                string
	codeHash          string
	compiled          wazero.CompiledModule
	granted           map[plugin.Permission]bool
	allowedHosts      []string
	configPlain       map[string]any
	allowPrivateHosts *bool
}

type invokeCtxKey struct{}

type invocationState struct {
	pluginID          string
	granted           map[plugin.Permission]bool
	allowedHosts      []string
	configPlain       map[string]any
	allowPrivateHosts bool
	callbacks         plugin.HostCallbacks
	onLog             func(pluginID, level, msg string)
	httpTransport     http.RoundTripper
}

// Engine compiles, caches, and executes L1 Wasm plugins in strict sandboxes.
type Engine struct {
	mu      sync.RWMutex
	cfg     Config
	cache   wazero.CompilationCache
	rt      wazero.Runtime
	plugins map[string]*loadedPlugin
	closed  bool
}

// NewEngine initializes a pure-Go wazero-backed Wasm plugin engine.
func NewEngine(ctx context.Context, cfg Config) (*Engine, error) {
	if cfg.MemoryLimitPages == 0 {
		cfg.MemoryLimitPages = DefaultMemoryLimitPages
	}
	if cfg.DefaultTimeout <= 0 {
		cfg.DefaultTimeout = DefaultCallTimeout
	}

	var (
		cache wazero.CompilationCache
		err   error
	)
	if cfg.CacheDir != "" {
		cache, err = wazero.NewCompilationCacheWithDir(cfg.CacheDir)
		if err != nil {
			return nil, fmt.Errorf("wasm: init compilation cache dir %q: %w", cfg.CacheDir, err)
		}
	} else {
		cache = wazero.NewCompilationCache()
	}

	rtCfg := wazero.NewRuntimeConfig().
		WithCompilationCache(cache).
		WithMemoryLimitPages(cfg.MemoryLimitPages).
		WithCloseOnContextDone(true)

	rt := wazero.NewRuntimeWithConfig(ctx, rtCfg)

	e := &Engine{
		cfg:     cfg,
		cache:   cache,
		rt:      rt,
		plugins: make(map[string]*loadedPlugin),
	}

	// Sandboxed WASI: zero filesystem mounts, zero ambient env/args.
	if _, err := wasi_snapshot_preview1.Instantiate(ctx, rt); err != nil {
		_ = rt.Close(ctx)
		_ = cache.Close(ctx)
		return nil, fmt.Errorf("wasm: instantiate wasi: %w", err)
	}

	if err := e.registerHostModule(ctx); err != nil {
		_ = rt.Close(ctx)
		_ = cache.Close(ctx)
		return nil, err
	}
	return e, nil
}

// Close releases all compiled modules, the wazero runtime, and the compilation cache.
func (e *Engine) Close(ctx context.Context) error {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil
	}
	e.closed = true
	plugins := e.plugins
	e.plugins = make(map[string]*loadedPlugin)
	e.mu.Unlock()

	var firstErr error
	for _, lp := range plugins {
		if err := lp.compiled.Close(ctx); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if err := e.rt.Close(ctx); err != nil && firstErr == nil {
		firstErr = err
	}
	if err := e.cache.Close(ctx); err != nil && firstErr == nil {
		firstErr = err
	}
	return firstErr
}

// LoadPlugin compiles wasmBytes and registers (or updates) the plugin in the engine.
func (e *Engine) LoadPlugin(ctx context.Context, spec PluginSpec) error {
	if strings.TrimSpace(spec.PluginID) == "" {
		return errors.New("wasm: plugin ID is required")
	}
	if len(spec.WasmBytes) == 0 {
		return errors.New("wasm: wasm binary is empty")
	}
	sum := sha256.Sum256(spec.WasmBytes)
	codeHash := hex.EncodeToString(sum[:])

	granted := make(map[plugin.Permission]bool, len(spec.GrantedPermissions))
	for _, p := range spec.GrantedPermissions {
		granted[p] = true
	}
	hosts := append([]string(nil), spec.AllowedHosts...)
	cfgCopy := make(map[string]any, len(spec.ConfigPlain))
	for k, v := range spec.ConfigPlain {
		cfgCopy[k] = v
	}

	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return errors.New("wasm: engine is closed")
	}
	if prev, exists := e.plugins[spec.PluginID]; exists && prev.codeHash == codeHash {
		prev.granted = granted
		prev.allowedHosts = hosts
		prev.configPlain = cfgCopy
		prev.allowPrivateHosts = spec.AllowPrivateHosts
		e.mu.Unlock()
		return nil
	}
	e.mu.Unlock()

	compiled, err := e.rt.CompileModule(ctx, spec.WasmBytes)
	if err != nil {
		return fmt.Errorf("wasm: compile plugin %q: %w", spec.PluginID, err)
	}

	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		_ = compiled.Close(ctx)
		return errors.New("wasm: engine is closed")
	}
	prev := e.plugins[spec.PluginID]
	e.plugins[spec.PluginID] = &loadedPlugin{
		id:                spec.PluginID,
		codeHash:          codeHash,
		compiled:          compiled,
		granted:           granted,
		allowedHosts:      hosts,
		configPlain:       cfgCopy,
		allowPrivateHosts: spec.AllowPrivateHosts,
	}
	shouldClosePrev := prev != nil && prev.codeHash != codeHash && !e.isCodeHashInUseLocked(prev.codeHash)
	e.mu.Unlock()

	if shouldClosePrev {
		_ = prev.compiled.Close(ctx)
	}
	return nil
}

func (e *Engine) isCodeHashInUseLocked(codeHash string) bool {
	for _, lp := range e.plugins {
		if lp.codeHash == codeHash {
			return true
		}
	}
	return false
}

// UpdatePluginPolicy updates granted permissions, allowed hosts, and config without recompiling.
func (e *Engine) UpdatePluginPolicy(pluginID string, granted []plugin.Permission, allowedHosts []string, configPlain map[string]any) {
	e.mu.Lock()
	defer e.mu.Unlock()
	lp, ok := e.plugins[pluginID]
	if !ok {
		return
	}
	g := make(map[plugin.Permission]bool, len(granted))
	for _, p := range granted {
		g[p] = true
	}
	lp.granted = g
	lp.allowedHosts = append([]string(nil), allowedHosts...)
	c := make(map[string]any, len(configPlain))
	for k, v := range configPlain {
		c[k] = v
	}
	lp.configPlain = c
}

// UnloadPlugin removes and closes a compiled plugin module if no longer shared.
func (e *Engine) UnloadPlugin(ctx context.Context, pluginID string) error {
	e.mu.Lock()
	lp := e.plugins[pluginID]
	delete(e.plugins, pluginID)
	shouldClose := lp != nil && !e.isCodeHashInUseLocked(lp.codeHash)
	e.mu.Unlock()
	if shouldClose {
		return lp.compiled.Close(ctx)
	}
	return nil
}

// HasExport reports whether a loaded plugin exports funcName.
func (e *Engine) HasExport(pluginID, funcName string) bool {
	e.mu.RLock()
	lp := e.plugins[pluginID]
	e.mu.RUnlock()
	if lp == nil {
		return false
	}
	_, ok := lp.compiled.ExportedFunctions()[funcName]
	return ok
}

// Call invokes an exported guest function using MyCode's linear-memory JSON ABI:
//
//	funcName(inPtr i32, inLen i32) -> i64  // (outPtr << 32) | outLen; bit 63 set = error string
func (e *Engine) Call(ctx context.Context, pluginID, funcName string, inputJSON []byte) ([]byte, error) {
	e.mu.RLock()
	if e.closed {
		e.mu.RUnlock()
		return nil, errors.New("wasm: engine is closed")
	}
	lp, ok := e.plugins[pluginID]
	if !ok {
		e.mu.RUnlock()
		return nil, fmt.Errorf("%w: %s", ErrPluginNotLoaded, pluginID)
	}
	granted := make(map[plugin.Permission]bool, len(lp.granted))
	for k, v := range lp.granted {
		granted[k] = v
	}
	allowedHosts := append([]string(nil), lp.allowedHosts...)
	cfgPlain := make(map[string]any, len(lp.configPlain))
	for k, v := range lp.configPlain {
		cfgPlain[k] = v
	}
	allowPrivate := e.cfg.AllowPrivateHosts
	if lp.allowPrivateHosts != nil {
		allowPrivate = *lp.allowPrivateHosts
	}
	compiled := lp.compiled
	callbacks := e.cfg.Callbacks
	onLog := e.cfg.OnLog
	httpTransport := e.cfg.HTTPTransport
	defaultTimeout := e.cfg.DefaultTimeout
	e.mu.RUnlock()

	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, defaultTimeout)
		defer cancel()
	}

	inv := &invocationState{
		pluginID:          pluginID,
		granted:           granted,
		allowedHosts:      allowedHosts,
		configPlain:       cfgPlain,
		allowPrivateHosts: allowPrivate,
		callbacks:         callbacks,
		onLog:             onLog,
		httpTransport:     httpTransport,
	}
	callCtx := context.WithValue(ctx, invokeCtxKey{}, inv)

	modCfg := wazero.NewModuleConfig().
		WithName("").
		WithStartFunctions().
		WithStdout(io.Discard).
		WithStderr(io.Discard)

	mod, err := e.rt.InstantiateModule(callCtx, compiled, modCfg)
	if err != nil {
		return nil, fmt.Errorf("wasm: instantiate %q: %w", pluginID, err)
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = mod.Close(closeCtx)
	}()

	if initFn := mod.ExportedFunction("_initialize"); initFn != nil {
		if _, err := initFn.Call(callCtx); err != nil {
			return nil, fmt.Errorf("wasm: _initialize %q: %w", pluginID, err)
		}
	}

	fn := mod.ExportedFunction(funcName)
	if fn == nil {
		return nil, fmt.Errorf("%w: %s.%s", ErrFunctionNotFound, pluginID, funcName)
	}

	mem := mod.Memory()
	if mem == nil {
		return nil, fmt.Errorf("%w: %s", ErrMemoryNotFound, pluginID)
	}

	var (
		inPtr        uint32
		inLen        = uint32(len(inputJSON))
		guestTrapped bool
	)
	if inLen > 0 {
		allocFn := mod.ExportedFunction("alloc")
		if allocFn == nil {
			allocFn = mod.ExportedFunction("malloc")
		}
		if allocFn == nil {
			return nil, fmt.Errorf("wasm: plugin %q missing alloc/malloc export for %d-byte input", pluginID, inLen)
		}
		res, err := allocFn.Call(callCtx, uint64(inLen))
		if err != nil {
			return nil, fmt.Errorf("wasm: alloc(%d) in %q: %w", inLen, pluginID, err)
		}
		if len(res) == 0 {
			return nil, fmt.Errorf("wasm: alloc returned no pointer in %q", pluginID)
		}
		inPtr = uint32(res[0])
		if !mem.Write(inPtr, inputJSON) {
			return nil, fmt.Errorf("wasm: linear memory write out of range (ptr=%d len=%d) in %q", inPtr, inLen, pluginID)
		}
		defer func() {
			if !guestTrapped {
				callGuestDealloc(callCtx, mod, inPtr, inLen)
			}
		}()
	}

	results, err := fn.Call(callCtx, uint64(inPtr), uint64(inLen))
	if err != nil {
		guestTrapped = true
		if errors.Is(callCtx.Err(), context.DeadlineExceeded) {
			return nil, fmt.Errorf("wasm: %s.%s timed out: %w", pluginID, funcName, context.DeadlineExceeded)
		}
		if errors.Is(callCtx.Err(), context.Canceled) {
			return nil, fmt.Errorf("wasm: %s.%s canceled: %w", pluginID, funcName, context.Canceled)
		}
		return nil, fmt.Errorf("wasm: invoke %s.%s: %w", pluginID, funcName, err)
	}
	if len(results) == 0 || results[0] == 0 {
		return nil, nil
	}

	packed := results[0]
	isErr := (packed & (uint64(1) << 63)) != 0
	outPtr := uint32((packed >> 32) & 0x7fffffff)
	outLen := uint32(packed & 0xffffffff)
	if outLen == 0 {
		if isErr {
			return nil, fmt.Errorf("%w: %s.%s failed", ErrGuestError, pluginID, funcName)
		}
		return nil, nil
	}
	raw, ok := mem.Read(outPtr, outLen)
	if !ok {
		return nil, fmt.Errorf("wasm: linear memory read out of range (ptr=%d len=%d) in %q", outPtr, outLen, pluginID)
	}
	copied := make([]byte, len(raw))
	copy(copied, raw)
	if isErr {
		return nil, fmt.Errorf("%w: %s", ErrGuestError, string(copied))
	}
	return copied, nil
}

// callGuestDealloc releases a host-allocated input slice in guest linear memory
// when the guest exports a compatible dealloc(ptr, len), dealloc(ptr), or free(ptr).
func callGuestDealloc(ctx context.Context, mod api.Module, ptr, size uint32) {
	if ctx.Err() != nil || mod == nil || size == 0 {
		return
	}
	if fn := mod.ExportedFunction("dealloc"); fn != nil {
		params := fn.Definition().ParamTypes()
		switch len(params) {
		case 2:
			if params[0] == api.ValueTypeI32 && params[1] == api.ValueTypeI32 {
				_, _ = fn.Call(ctx, uint64(ptr), uint64(size))
			}
		case 1:
			if params[0] == api.ValueTypeI32 {
				_, _ = fn.Call(ctx, uint64(ptr))
			}
		}
		return
	}
	if fn := mod.ExportedFunction("free"); fn != nil {
		params := fn.Definition().ParamTypes()
		if len(params) == 1 && params[0] == api.ValueTypeI32 {
			_, _ = fn.Call(ctx, uint64(ptr))
		}
	}
}

// EvaluateHook dispatches a workspace.hook evaluation to the guest's on_workspace_hook export.
func (e *Engine) EvaluateHook(ctx context.Context, pluginID string, req plugin.HookRequest) (*plugin.HookDecision, error) {
	payload, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	out, err := e.Call(ctx, pluginID, "on_workspace_hook", payload)
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return &plugin.HookDecision{Allow: true}, nil
	}
	var dec plugin.HookDecision
	if err := json.Unmarshal(out, &dec); err != nil {
		return nil, fmt.Errorf("wasm: decode hook decision from %q: %w", pluginID, err)
	}
	return &dec, nil
}

// RenderUIView dispatches an SDUI view render call to render_ui_view.
func (e *Engine) RenderUIView(ctx context.Context, pluginID string, req ViewRequest) (*sdui.UIResponse, error) {
	payload, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	out, err := e.Call(ctx, pluginID, "render_ui_view", payload)
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return &sdui.UIResponse{}, nil
	}
	var resp sdui.UIResponse
	if err := json.Unmarshal(out, &resp); err != nil {
		return nil, fmt.Errorf("wasm: decode render_ui_view from %q: %w", pluginID, err)
	}
	return &resp, nil
}

// HandleUIEvent dispatches an SDUI interaction event to handle_ui_event.
func (e *Engine) HandleUIEvent(ctx context.Context, pluginID string, ev sdui.UIEvent) (*sdui.UIResponse, error) {
	payload, err := json.Marshal(ev)
	if err != nil {
		return nil, err
	}
	out, err := e.Call(ctx, pluginID, "handle_ui_event", payload)
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return &sdui.UIResponse{}, nil
	}
	var resp sdui.UIResponse
	if err := json.Unmarshal(out, &resp); err != nil {
		return nil, fmt.Errorf("wasm: decode handle_ui_event from %q: %w", pluginID, err)
	}
	return &resp, nil
}

// GetUIPatches invokes get_ui_patches to fetch dynamic UI patches from the plugin.
func (e *Engine) GetUIPatches(ctx context.Context, pluginID string) ([]sdui.UIPatch, error) {
	out, err := e.Call(ctx, pluginID, "get_ui_patches", []byte("{}"))
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, nil
	}
	var patches []sdui.UIPatch
	if err := json.Unmarshal(out, &patches); err != nil {
		return nil, fmt.Errorf("wasm: decode get_ui_patches from %q: %w", pluginID, err)
	}
	return patches, nil
}

// RunCron invokes run_cron for a scheduled task name.
func (e *Engine) RunCron(ctx context.Context, pluginID, taskName string) error {
	payload, err := json.Marshal(struct {
		Name string `json:"name"`
	}{Name: taskName})
	if err != nil {
		return err
	}
	_, err = e.Call(ctx, pluginID, "run_cron", payload)
	return err
}

func (e *Engine) registerHostModule(ctx context.Context) error {
	i32x4 := []api.ValueType{api.ValueTypeI32, api.ValueTypeI32, api.ValueTypeI32, api.ValueTypeI32}
	i32x2 := []api.ValueType{api.ValueTypeI32, api.ValueTypeI32}
	retI32 := []api.ValueType{api.ValueTypeI32}

	_, err := e.rt.NewHostModuleBuilder(HostModuleName).
		NewFunctionBuilder().WithGoModuleFunction(api.GoModuleFunc(hostLog), i32x4, retI32).Export("host_log").
		NewFunctionBuilder().WithGoModuleFunction(api.GoModuleFunc(hostKVGet), i32x4, retI32).Export("host_kv_get").
		NewFunctionBuilder().WithGoModuleFunction(api.GoModuleFunc(hostKVPut), i32x4, retI32).Export("host_kv_put").
		NewFunctionBuilder().WithGoModuleFunction(api.GoModuleFunc(hostKVDelete), i32x2, retI32).Export("host_kv_delete").
		NewFunctionBuilder().WithGoModuleFunction(api.GoModuleFunc(hostConfigGet), i32x4, retI32).Export("host_config_get").
		NewFunctionBuilder().WithGoModuleFunction(api.GoModuleFunc(hostHTTPRequest), i32x4, retI32).Export("host_http_request").
		NewFunctionBuilder().WithGoModuleFunction(api.GoModuleFunc(hostNotify), i32x2, retI32).Export("host_notify").
		Instantiate(ctx)
	if err != nil {
		return fmt.Errorf("wasm: instantiate host module %q: %w", HostModuleName, err)
	}
	return nil
}

func getInvocation(ctx context.Context) *invocationState {
	inv, _ := ctx.Value(invokeCtxKey{}).(*invocationState)
	return inv
}

func writeGuestOut(mem api.Memory, outPtr, outCap uint32, data []byte) int32 {
	if uint32(len(data)) > outCap {
		return ErrCodeBufferTooSmall
	}
	if !mem.Write(outPtr, data) {
		return ErrCodeInvalidInput
	}
	return int32(len(data))
}

func hostLog(ctx context.Context, mod api.Module, stack []uint64) {
	inv := getInvocation(ctx)
	mem := mod.Memory()
	if inv == nil || mem == nil {
		stack[0] = api.EncodeI32(ErrCodeInternal)
		return
	}
	lvlBytes, ok1 := mem.Read(uint32(stack[0]), uint32(stack[1]))
	msgBytes, ok2 := mem.Read(uint32(stack[2]), uint32(stack[3]))
	if !ok1 || !ok2 {
		stack[0] = api.EncodeI32(ErrCodeInvalidInput)
		return
	}
	lvl := strings.ToLower(strings.TrimSpace(string(lvlBytes)))
	if lvl == "" {
		lvl = "info"
	}
	msg := string(msgBytes)
	if len(msg) > MaxLogMessageBytes {
		msg = msg[:MaxLogMessageBytes]
	}
	if inv.onLog != nil {
		inv.onLog(inv.pluginID, lvl, msg)
	}
	stack[0] = api.EncodeI32(HostOK)
}

type kvGetRequest struct {
	Collection string `json:"collection"`
	Key        string `json:"key"`
}

type kvGetResponse struct {
	Value   []byte `json:"value"`
	Version int64  `json:"version"`
	Found   bool   `json:"found"`
}

func hostKVGet(ctx context.Context, mod api.Module, stack []uint64) {
	inv := getInvocation(ctx)
	mem := mod.Memory()
	if inv == nil || mem == nil {
		stack[0] = api.EncodeI32(ErrCodeInternal)
		return
	}
	if !inv.granted[plugin.PermKVStorage] {
		stack[0] = api.EncodeI32(ErrCodePermissionDenied)
		return
	}
	if inv.callbacks == nil {
		stack[0] = api.EncodeI32(ErrCodeInternal)
		return
	}
	reqBytes, ok := mem.Read(uint32(stack[0]), uint32(stack[1]))
	if !ok {
		stack[0] = api.EncodeI32(ErrCodeInvalidInput)
		return
	}
	var req kvGetRequest
	if err := json.Unmarshal(reqBytes, &req); err != nil || req.Collection == "" || req.Key == "" {
		stack[0] = api.EncodeI32(ErrCodeInvalidInput)
		return
	}
	if strings.HasPrefix(req.Collection, "__host_") {
		stack[0] = api.EncodeI32(ErrCodePermissionDenied)
		return
	}
	val, ver, found, err := inv.callbacks.KVGet(ctx, inv.pluginID, req.Collection, req.Key)
	if err != nil {
		stack[0] = api.EncodeI32(ErrCodeInternal)
		return
	}
	if !found {
		stack[0] = api.EncodeI32(ErrCodeNotFound)
		return
	}
	out, err := json.Marshal(kvGetResponse{Value: val, Version: ver, Found: true})
	if err != nil {
		stack[0] = api.EncodeI32(ErrCodeInternal)
		return
	}
	stack[0] = api.EncodeI32(writeGuestOut(mem, uint32(stack[2]), uint32(stack[3]), out))
}

type kvPutRequest struct {
	Collection      string `json:"collection"`
	Key             string `json:"key"`
	Value           []byte `json:"value"`
	ExpectedVersion *int64 `json:"expected_version,omitempty"`
	TTLSeconds      int64  `json:"ttl_seconds,omitempty"`
}

type kvPutResponse struct {
	Version int64 `json:"version"`
}

func hostKVPut(ctx context.Context, mod api.Module, stack []uint64) {
	inv := getInvocation(ctx)
	mem := mod.Memory()
	if inv == nil || mem == nil {
		stack[0] = api.EncodeI32(ErrCodeInternal)
		return
	}
	if !inv.granted[plugin.PermKVStorage] {
		stack[0] = api.EncodeI32(ErrCodePermissionDenied)
		return
	}
	if inv.callbacks == nil {
		stack[0] = api.EncodeI32(ErrCodeInternal)
		return
	}
	reqBytes, ok := mem.Read(uint32(stack[0]), uint32(stack[1]))
	if !ok {
		stack[0] = api.EncodeI32(ErrCodeInvalidInput)
		return
	}
	var req kvPutRequest
	if err := json.Unmarshal(reqBytes, &req); err != nil || req.Collection == "" || req.Key == "" {
		stack[0] = api.EncodeI32(ErrCodeInvalidInput)
		return
	}
	if strings.HasPrefix(req.Collection, "__host_") {
		stack[0] = api.EncodeI32(ErrCodePermissionDenied)
		return
	}
	ttl := time.Duration(req.TTLSeconds) * time.Second
	ver, err := inv.callbacks.KVPut(ctx, inv.pluginID, req.Collection, req.Key, req.Value, req.ExpectedVersion, ttl)
	if err != nil {
		if errors.Is(err, plugin.ErrConflict) {
			stack[0] = api.EncodeI32(ErrCodeConflict)
			return
		}
		if errors.Is(err, plugin.ErrPermissionDenied) {
			stack[0] = api.EncodeI32(ErrCodePermissionDenied)
			return
		}
		stack[0] = api.EncodeI32(ErrCodeInternal)
		return
	}
	out, err := json.Marshal(kvPutResponse{Version: ver})
	if err != nil {
		stack[0] = api.EncodeI32(ErrCodeInternal)
		return
	}
	stack[0] = api.EncodeI32(writeGuestOut(mem, uint32(stack[2]), uint32(stack[3]), out))
}

func hostKVDelete(ctx context.Context, mod api.Module, stack []uint64) {
	inv := getInvocation(ctx)
	mem := mod.Memory()
	if inv == nil || mem == nil {
		stack[0] = api.EncodeI32(ErrCodeInternal)
		return
	}
	if !inv.granted[plugin.PermKVStorage] {
		stack[0] = api.EncodeI32(ErrCodePermissionDenied)
		return
	}
	if inv.callbacks == nil {
		stack[0] = api.EncodeI32(ErrCodeInternal)
		return
	}
	reqBytes, ok := mem.Read(uint32(stack[0]), uint32(stack[1]))
	if !ok {
		stack[0] = api.EncodeI32(ErrCodeInvalidInput)
		return
	}
	var req kvGetRequest
	if err := json.Unmarshal(reqBytes, &req); err != nil || req.Collection == "" || req.Key == "" {
		stack[0] = api.EncodeI32(ErrCodeInvalidInput)
		return
	}
	if strings.HasPrefix(req.Collection, "__host_") {
		stack[0] = api.EncodeI32(ErrCodePermissionDenied)
		return
	}
	if err := inv.callbacks.KVDelete(ctx, inv.pluginID, req.Collection, req.Key); err != nil {
		stack[0] = api.EncodeI32(ErrCodeInternal)
		return
	}
	stack[0] = api.EncodeI32(HostOK)
}

func hostConfigGet(ctx context.Context, mod api.Module, stack []uint64) {
	inv := getInvocation(ctx)
	mem := mod.Memory()
	if inv == nil || mem == nil {
		stack[0] = api.EncodeI32(ErrCodeInternal)
		return
	}
	keyBytes, ok := mem.Read(uint32(stack[0]), uint32(stack[1]))
	if !ok {
		stack[0] = api.EncodeI32(ErrCodeInvalidInput)
		return
	}
	key := strings.TrimSpace(string(keyBytes))
	var val any
	if key == "" {
		val = inv.configPlain
	} else {
		v, exists := inv.configPlain[key]
		if !exists {
			stack[0] = api.EncodeI32(ErrCodeNotFound)
			return
		}
		val = v
	}
	out, err := json.Marshal(val)
	if err != nil {
		stack[0] = api.EncodeI32(ErrCodeInternal)
		return
	}
	stack[0] = api.EncodeI32(writeGuestOut(mem, uint32(stack[2]), uint32(stack[3]), out))
}

type httpOutboundRequest struct {
	Method    string            `json:"method"`
	URL       string            `json:"url"`
	Headers   map[string]string `json:"headers,omitempty"`
	Body      []byte            `json:"body,omitempty"`
	TimeoutMs int               `json:"timeout_ms,omitempty"`
}

type httpOutboundResponse struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    []byte            `json:"body,omitempty"`
}

func hostHTTPRequest(ctx context.Context, mod api.Module, stack []uint64) {
	inv := getInvocation(ctx)
	mem := mod.Memory()
	if inv == nil || mem == nil {
		stack[0] = api.EncodeI32(ErrCodeInternal)
		return
	}
	if !inv.granted[plugin.PermHTTPOutbound] {
		stack[0] = api.EncodeI32(ErrCodePermissionDenied)
		return
	}
	reqBytes, ok := mem.Read(uint32(stack[0]), uint32(stack[1]))
	if !ok {
		stack[0] = api.EncodeI32(ErrCodeInvalidInput)
		return
	}
	var hreq httpOutboundRequest
	if err := json.Unmarshal(reqBytes, &hreq); err != nil || strings.TrimSpace(hreq.URL) == "" {
		stack[0] = api.EncodeI32(ErrCodeInvalidInput)
		return
	}
	if _, err := ValidateOutboundURL(hreq.URL, inv.allowedHosts, inv.allowPrivateHosts); err != nil {
		stack[0] = api.EncodeI32(ErrCodeHostBlocked)
		return
	}
	method := strings.ToUpper(strings.TrimSpace(hreq.Method))
	if method == "" {
		method = http.MethodGet
	}
	timeout := 5 * time.Second
	if hreq.TimeoutMs > 0 && hreq.TimeoutMs <= 30000 {
		timeout = time.Duration(hreq.TimeoutMs) * time.Millisecond
	}
	client := newGuardedHTTPClient(inv.allowedHosts, inv.allowPrivateHosts, timeout, inv.httpTransport)
	if inv.httpTransport == nil {
		defer client.CloseIdleConnections()
	}
	req, err := http.NewRequestWithContext(ctx, method, hreq.URL, bytes.NewReader(hreq.Body))
	if err != nil {
		stack[0] = api.EncodeI32(ErrCodeInvalidInput)
		return
	}
	for k, v := range hreq.Headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, ErrHostNotAllowed) || errors.Is(err, ErrPrivateIPDenied) || errors.Is(err, ErrInvalidURL) {
			stack[0] = api.EncodeI32(ErrCodeHostBlocked)
			return
		}
		stack[0] = api.EncodeI32(ErrCodeInternal)
		return
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxHTTPResponseBytes))
	if err != nil {
		stack[0] = api.EncodeI32(ErrCodeInternal)
		return
	}
	hdrs := make(map[string]string, len(resp.Header))
	for k, vals := range resp.Header {
		if len(vals) > 0 {
			hdrs[k] = vals[0]
		}
	}
	out, err := json.Marshal(httpOutboundResponse{
		Status:  resp.StatusCode,
		Headers: hdrs,
		Body:    body,
	})
	if err != nil {
		stack[0] = api.EncodeI32(ErrCodeInternal)
		return
	}
	stack[0] = api.EncodeI32(writeGuestOut(mem, uint32(stack[2]), uint32(stack[3]), out))
}

type notifyRequest struct {
	Title string    `json:"title"`
	Body  string    `json:"body"`
	Tone  sdui.Tone `json:"tone,omitempty"`
}

func hostNotify(ctx context.Context, mod api.Module, stack []uint64) {
	inv := getInvocation(ctx)
	mem := mod.Memory()
	if inv == nil || mem == nil {
		stack[0] = api.EncodeI32(ErrCodeInternal)
		return
	}
	if !inv.granted[plugin.PermNotifySend] {
		stack[0] = api.EncodeI32(ErrCodePermissionDenied)
		return
	}
	if inv.callbacks == nil {
		stack[0] = api.EncodeI32(ErrCodeInternal)
		return
	}
	reqBytes, ok := mem.Read(uint32(stack[0]), uint32(stack[1]))
	if !ok {
		stack[0] = api.EncodeI32(ErrCodeInvalidInput)
		return
	}
	var req notifyRequest
	if err := json.Unmarshal(reqBytes, &req); err != nil {
		stack[0] = api.EncodeI32(ErrCodeInvalidInput)
		return
	}
	if err := inv.callbacks.Notify(ctx, inv.pluginID, req.Title, req.Body, req.Tone); err != nil {
		stack[0] = api.EncodeI32(ErrCodeInternal)
		return
	}
	stack[0] = api.EncodeI32(HostOK)
}

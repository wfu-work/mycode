package wasm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
)

// Minimal WebAssembly v1 binary assembler for deterministic real wazero tests.
type wasmType struct {
	params  []byte
	results []byte
}
type wasmImport struct {
	mod, name string
	typeIdx   uint32
}
type wasmExport struct {
	name string
	kind byte
	idx  uint32
}
type wasmData struct {
	offset uint32
	bytes  []byte
}
type wasmBuilder struct {
	types    []wasmType
	imports  []wasmImport
	funcs    []uint32
	bodies   [][]byte
	exports  []wasmExport
	dataSegs []wasmData
	minPages uint32
}

const (
	valI32 byte = 0x7f
	valI64 byte = 0x7e
)

func (b *wasmBuilder) addType(params, results []byte) uint32 {
	idx := uint32(len(b.types))
	b.types = append(b.types, wasmType{params: params, results: results})
	return idx
}

func (b *wasmBuilder) addImportFunc(mod, name string, typeIdx uint32) uint32 {
	idx := uint32(len(b.imports))
	b.imports = append(b.imports, wasmImport{mod: mod, name: name, typeIdx: typeIdx})
	return idx
}

func (b *wasmBuilder) addFunc(typeIdx uint32, body []byte) uint32 {
	idx := uint32(len(b.imports) + len(b.funcs))
	b.funcs = append(b.funcs, typeIdx)
	var code bytes.Buffer
	writeULEB(&code, 0) // 0 locals
	code.Write(body)
	code.WriteByte(0x0b)
	b.bodies = append(b.bodies, code.Bytes())
	return idx
}

func (b *wasmBuilder) addExportFunc(name string, idx uint32) {
	b.exports = append(b.exports, wasmExport{name: name, kind: 0x00, idx: idx})
}

func (b *wasmBuilder) addExportMemory(name string) {
	b.exports = append(b.exports, wasmExport{name: name, kind: 0x02, idx: 0})
}

func (b *wasmBuilder) addData(offset uint32, data []byte) {
	b.dataSegs = append(b.dataSegs, wasmData{offset: offset, bytes: append([]byte(nil), data...)})
}

func (b *wasmBuilder) build() []byte {
	var out bytes.Buffer
	out.Write([]byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00})
	if len(b.types) > 0 {
		var sec bytes.Buffer
		writeULEB(&sec, uint32(len(b.types)))
		for _, t := range b.types {
			sec.WriteByte(0x60)
			writeULEB(&sec, uint32(len(t.params)))
			sec.Write(t.params)
			writeULEB(&sec, uint32(len(t.results)))
			sec.Write(t.results)
		}
		writeSection(&out, 1, sec.Bytes())
	}
	if len(b.imports) > 0 {
		var sec bytes.Buffer
		writeULEB(&sec, uint32(len(b.imports)))
		for _, imp := range b.imports {
			writeName(&sec, imp.mod)
			writeName(&sec, imp.name)
			sec.WriteByte(0x00)
			writeULEB(&sec, imp.typeIdx)
		}
		writeSection(&out, 2, sec.Bytes())
	}
	if len(b.funcs) > 0 {
		var sec bytes.Buffer
		writeULEB(&sec, uint32(len(b.funcs)))
		for _, ti := range b.funcs {
			writeULEB(&sec, ti)
		}
		writeSection(&out, 3, sec.Bytes())
	}
	minP := b.minPages
	if minP == 0 {
		minP = 1
	}
	var memSec bytes.Buffer
	writeULEB(&memSec, 1)
	memSec.WriteByte(0x00)
	writeULEB(&memSec, minP)
	writeSection(&out, 5, memSec.Bytes())

	if len(b.exports) > 0 {
		var sec bytes.Buffer
		writeULEB(&sec, uint32(len(b.exports)))
		for _, ex := range b.exports {
			writeName(&sec, ex.name)
			sec.WriteByte(ex.kind)
			writeULEB(&sec, ex.idx)
		}
		writeSection(&out, 7, sec.Bytes())
	}
	if len(b.bodies) > 0 {
		var sec bytes.Buffer
		writeULEB(&sec, uint32(len(b.bodies)))
		for _, body := range b.bodies {
			writeULEB(&sec, uint32(len(body)))
			sec.Write(body)
		}
		writeSection(&out, 10, sec.Bytes())
	}
	if len(b.dataSegs) > 0 {
		var sec bytes.Buffer
		writeULEB(&sec, uint32(len(b.dataSegs)))
		for _, seg := range b.dataSegs {
			writeULEB(&sec, 0)
			sec.WriteByte(0x41) // i32.const
			writeSLEB(&sec, int64(seg.offset))
			sec.WriteByte(0x0b)
			writeULEB(&sec, uint32(len(seg.bytes)))
			sec.Write(seg.bytes)
		}
		writeSection(&out, 11, sec.Bytes())
	}
	return out.Bytes()
}

func writeSection(out *bytes.Buffer, id byte, payload []byte) {
	out.WriteByte(id)
	writeULEB(out, uint32(len(payload)))
	out.Write(payload)
}

func writeName(out *bytes.Buffer, s string) {
	writeULEB(out, uint32(len(s)))
	out.WriteString(s)
}

func writeULEB(out *bytes.Buffer, v uint32) {
	for {
		b := byte(v & 0x7f)
		v >>= 7
		if v != 0 {
			b |= 0x80
		}
		out.WriteByte(b)
		if v == 0 {
			break
		}
	}
}

func writeSLEB(out *bytes.Buffer, v int64) {
	for {
		b := byte(v & 0x7f)
		v >>= 7
		done := (v == 0 && b&0x40 == 0) || (v == -1 && b&0x40 != 0)
		if !done {
			b |= 0x80
		}
		out.WriteByte(b)
		if done {
			break
		}
	}
}

func opI32Const(v int32) []byte {
	var b bytes.Buffer
	b.WriteByte(0x41)
	writeSLEB(&b, int64(v))
	return b.Bytes()
}

func opI64Const(v int64) []byte {
	var b bytes.Buffer
	b.WriteByte(0x42)
	writeSLEB(&b, v)
	return b.Bytes()
}

func opCall(idx uint32) []byte {
	var b bytes.Buffer
	b.WriteByte(0x10)
	writeULEB(&b, idx)
	return b.Bytes()
}

// buildStaticHookWasm returns a real Wasm module exporting alloc and on_workspace_hook
// returning decisionJSON verbatim and calling host_log("info", "checked").
func buildStaticHookWasm(decisionJSON []byte) []byte {
	var wb wasmBuilder
	tAlloc := wb.addType([]byte{valI32}, []byte{valI32})
	tEntry := wb.addType([]byte{valI32, valI32}, []byte{valI64})
	tLog := wb.addType([]byte{valI32, valI32, valI32, valI32}, []byte{valI32})

	logFn := wb.addImportFunc(HostModuleName, "host_log", tLog)
	wb.addData(256, []byte("info"))
	wb.addData(272, []byte("checked"))
	wb.addData(512, decisionJSON)

	allocFn := wb.addFunc(tAlloc, opI32Const(2048))
	var hookBody bytes.Buffer
	hookBody.Write(opI32Const(256))
	hookBody.Write(opI32Const(4))
	hookBody.Write(opI32Const(272))
	hookBody.Write(opI32Const(7))
	hookBody.Write(opCall(logFn))
	hookBody.WriteByte(0x1a) // drop
	packed := (int64(512) << 32) | int64(len(decisionJSON))
	hookBody.Write(opI64Const(packed))
	hookFn := wb.addFunc(tEntry, hookBody.Bytes())

	wb.addExportMemory("memory")
	wb.addExportFunc("alloc", allocFn)
	wb.addExportFunc("on_workspace_hook", hookFn)
	return wb.build()
}

func buildInfiniteLoopWasm() []byte {
	var wb wasmBuilder
	tAlloc := wb.addType([]byte{valI32}, []byte{valI32})
	tEntry := wb.addType([]byte{valI32, valI32}, []byte{valI64})
	allocFn := wb.addFunc(tAlloc, opI32Const(1024))
	// loop 0x03 0x40; br 0 0x0c 0x00; end 0x0b; i64.const 0
	body := append([]byte{0x03, 0x40, 0x0c, 0x00, 0x0b}, opI64Const(0)...)
	hookFn := wb.addFunc(tEntry, body)
	wb.addExportMemory("memory")
	wb.addExportFunc("alloc", allocFn)
	wb.addExportFunc("on_workspace_hook", hookFn)
	return wb.build()
}

func TestWasmEvaluateHookAndTimeoutAndMemoryCap(t *testing.T) {
	ctx := context.Background()
	var logged []string
	eng, err := NewEngine(ctx, Config{
		CacheDir:         t.TempDir(),
		MemoryLimitPages: 16, // 1 MiB cap for fast test verification
		DefaultTimeout:   200 * time.Millisecond,
		OnLog: func(pluginID, level, msg string) {
			logged = append(logged, pluginID+":"+level+":"+msg)
		},
	})
	if err != nil {
		t.Fatalf("new engine: %v", err)
	}
	defer eng.Close(ctx)

	decBytes, _ := json.Marshal(plugin.HookDecision{
		Allow:       false,
		BlockCode:   "DANGEROUS_CMD",
		BlockReason: "blocked rm -rf",
	})
	if err := eng.LoadPlugin(ctx, PluginSpec{
		PluginID:           "tool-guard",
		WasmBytes:          buildStaticHookWasm(decBytes),
		GrantedPermissions: []plugin.Permission{plugin.PermWorkspaceHook},
	}); err != nil {
		t.Fatalf("load tool-guard: %v", err)
	}

	dec, err := eng.EvaluateHook(ctx, "tool-guard", plugin.HookRequest{
		Stage:       plugin.HookPreToolUse,
		ToolName:    "Bash",
		ToolCommand: "rm -rf /",
	})
	if err != nil {
		t.Fatalf("evaluate hook: %v", err)
	}
	if dec.Allow || dec.BlockCode != "DANGEROUS_CMD" {
		t.Fatalf("unexpected hook decision: %+v", dec)
	}
	if len(logged) != 1 || logged[0] != "tool-guard:info:checked" {
		t.Fatalf("unexpected logs: %+v", logged)
	}

	// Infinite loop must be terminated strictly by context deadline.
	if err := eng.LoadPlugin(ctx, PluginSpec{
		PluginID:           "looper",
		WasmBytes:          buildInfiniteLoopWasm(),
		GrantedPermissions: []plugin.Permission{plugin.PermWorkspaceHook},
	}); err != nil {
		t.Fatalf("load looper: %v", err)
	}
	loopCtx, cancel := context.WithTimeout(ctx, 80*time.Millisecond)
	defer cancel()
	_, err = eng.EvaluateHook(loopCtx, "looper", plugin.HookRequest{Stage: plugin.HookPreToolUse})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded for infinite loop, got: %v", err)
	}

	// Module requesting more pages than MemoryLimitPages must fail instantiation.
	var bigWB wasmBuilder
	bigWB.minPages = 32 // exceeds 16 page cap
	tEntry := bigWB.addType([]byte{valI32, valI32}, []byte{valI64})
	bigWB.addExportMemory("memory")
	bigWB.addExportFunc("on_workspace_hook", bigWB.addFunc(tEntry, opI64Const(0)))
	if err := eng.LoadPlugin(ctx, PluginSpec{
		PluginID:  "mem-hog",
		WasmBytes: bigWB.build(),
	}); err == nil {
		_, err = eng.EvaluateHook(ctx, "mem-hog", plugin.HookRequest{Stage: plugin.HookPreToolUse})
	}
	if err == nil {
		t.Fatal("expected memory limit error for oversized wasm module")
	}
}

func TestSSRFAndAllowedHostsGuard(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	// Loopback URL denied even when host matches wildcard when allowPrivate=false.
	if _, err := ValidateOutboundURL(srv.URL, []string{"*"}, false); !errors.Is(err, ErrPrivateIPDenied) {
		t.Fatalf("expected ErrPrivateIPDenied for %s, got %v", srv.URL, err)
	}
	// Host not in allowlist denied.
	if _, err := ValidateOutboundURL("https://evil.example.com/x", []string{"api.github.com"}, false); !errors.Is(err, ErrHostNotAllowed) {
		t.Fatalf("expected ErrHostNotAllowed, got %v", err)
	}
	// Allowed public host succeeds validation.
	if _, err := ValidateOutboundURL("https://api.github.com/repos", []string{"*.github.com"}, false); err != nil {
		t.Fatalf("expected allowed subdomain to pass: %v", err)
	}
	// Private IP allowed only when allowPrivate=true.
	if _, err := ValidateOutboundURL(srv.URL, []string{"127.0.0.1"}, true); err != nil {
		t.Fatalf("expected loopback allowed when allowPrivate=true: %v", err)
	}
	// Metadata endpoint denied.
	if _, err := ValidateOutboundURL("http://metadata.google.internal/computeMetadata/v1/", []string{"*"}, false); !errors.Is(err, ErrPrivateIPDenied) {
		t.Fatalf("expected metadata endpoint blocked, got %v", err)
	}
	_ = strings.TrimSpace
	_ = sdui.ToneNeutral
}

type stubWasmCallbacks struct {
	kv map[string]struct {
		val []byte
		ver int64
	}
}

func (s *stubWasmCallbacks) KVGet(_ context.Context, pluginID, collection, key string) ([]byte, int64, bool, error) {
	rec, ok := s.kv[pluginID+"/"+collection+"/"+key]
	if !ok {
		return nil, 0, false, nil
	}
	return append([]byte(nil), rec.val...), rec.ver, true, nil
}

func (s *stubWasmCallbacks) KVPut(_ context.Context, pluginID, collection, key string, value []byte, _ *int64, _ time.Duration) (int64, error) {
	if s.kv == nil {
		s.kv = make(map[string]struct {
			val []byte
			ver int64
		})
	}
	k := pluginID + "/" + collection + "/" + key
	ver := s.kv[k].ver + 1
	s.kv[k] = struct {
		val []byte
		ver int64
	}{val: append([]byte(nil), value...), ver: ver}
	return ver, nil
}

func (s *stubWasmCallbacks) KVDelete(_ context.Context, pluginID, collection, key string) error {
	delete(s.kv, pluginID+"/"+collection+"/"+key)
	return nil
}

func (s *stubWasmCallbacks) Notify(context.Context, string, string, string, sdui.Tone) error {
	return nil
}
func (s *stubWasmCallbacks) WorkspaceInfo(context.Context, string) (*plugin.WorkspaceSnapshot, error) {
	return nil, nil
}
func (s *stubWasmCallbacks) SessionInfo(context.Context, string, string) (*plugin.SessionSnapshot, error) {
	return nil, nil
}
func (s *stubWasmCallbacks) ListLiveSessions(context.Context, string) (*plugin.LiveSessionsSnapshot, error) {
	return nil, nil
}
func (s *stubWasmCallbacks) ReadWorkspaceFile(context.Context, string, string, string, int64) ([]byte, error) {
	return nil, nil
}
func (s *stubWasmCallbacks) ListWorkspaceDir(context.Context, string, string, string) ([]plugin.WorkspaceDirEntry, error) {
	return nil, nil
}
func (s *stubWasmCallbacks) RemoteBridgeEndpoint(context.Context, string) (*plugin.RemoteBridgeEndpoint, error) {
	return nil, nil
}
func (s *stubWasmCallbacks) TaskDispatch(context.Context, string, plugin.TaskDispatchRequest) (*plugin.TaskDispatchResult, error) {
	return nil, nil
}

func TestWasmDeallocSafetyAndHostImportsABI(t *testing.T) {
	ctx := context.Background()
	var logs []string
	cb := &stubWasmCallbacks{}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect-cred" {
			http.Redirect(w, r, "https://user:pass@api.example.com/secret", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte("pong"))
	}))
	defer srv.Close()

	eng, err := NewEngine(ctx, Config{
		CacheDir:       t.TempDir(),
		DefaultTimeout: 2 * time.Second,
		Callbacks:      cb,
		OnLog: func(pluginID, level, msg string) {
			logs = append(logs, pluginID+":"+level+":"+msg)
		},
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close(ctx)

	// 1. Guest exporting 2-arg dealloc(ptr, len) logs when freed.
	var wb2 wasmBuilder
	tAlloc := wb2.addType([]byte{valI32}, []byte{valI32})
	tDealloc2 := wb2.addType([]byte{valI32, valI32}, nil)
	tEntry := wb2.addType([]byte{valI32, valI32}, []byte{valI64})
	tLog := wb2.addType([]byte{valI32, valI32, valI32, valI32}, []byte{valI32})
	logFn2 := wb2.addImportFunc(HostModuleName, "host_log", tLog)
	wb2.addData(128, []byte("info"))
	wb2.addData(144, []byte("dealloc2"))
	wb2.addData(256, []byte(`{"allow":true}`))
	var d2Body bytes.Buffer
	d2Body.Write(opI32Const(128))
	d2Body.Write(opI32Const(4))
	d2Body.Write(opI32Const(144))
	d2Body.Write(opI32Const(8))
	d2Body.Write(opCall(logFn2))
	d2Body.WriteByte(0x1a)
	wb2.addExportMemory("memory")
	wb2.addExportFunc("alloc", wb2.addFunc(tAlloc, opI32Const(2048)))
	wb2.addExportFunc("dealloc", wb2.addFunc(tDealloc2, d2Body.Bytes()))
	wb2.addExportFunc("on_workspace_hook", wb2.addFunc(tEntry, opI64Const((int64(256)<<32)|14)))

	if err := eng.LoadPlugin(ctx, PluginSpec{
		PluginID:  "dealloc-2arg",
		WasmBytes: wb2.build(),
	}); err != nil {
		t.Fatalf("load dealloc-2arg: %v", err)
	}
	if _, err := eng.EvaluateHook(ctx, "dealloc-2arg", plugin.HookRequest{Stage: plugin.HookPreToolUse}); err != nil {
		t.Fatalf("evaluate dealloc-2arg: %v", err)
	}
	if len(logs) != 1 || logs[0] != "dealloc-2arg:info:dealloc2" {
		t.Fatalf("expected 2-arg dealloc log, got %v", logs)
	}

	// 2. Guest exporting 1-arg dealloc(ptr) must also be called safely.
	logs = nil
	var wb1 wasmBuilder
	tAlloc1 := wb1.addType([]byte{valI32}, []byte{valI32})
	tDealloc1 := wb1.addType([]byte{valI32}, nil)
	tEntry1 := wb1.addType([]byte{valI32, valI32}, []byte{valI64})
	tLog1 := wb1.addType([]byte{valI32, valI32, valI32, valI32}, []byte{valI32})
	logFn1 := wb1.addImportFunc(HostModuleName, "host_log", tLog1)
	wb1.addData(128, []byte("info"))
	wb1.addData(144, []byte("dealloc1"))
	wb1.addData(256, []byte(`{"allow":true}`))
	var d1Body bytes.Buffer
	d1Body.Write(opI32Const(128))
	d1Body.Write(opI32Const(4))
	d1Body.Write(opI32Const(144))
	d1Body.Write(opI32Const(8))
	d1Body.Write(opCall(logFn1))
	d1Body.WriteByte(0x1a)
	wb1.addExportMemory("memory")
	wb1.addExportFunc("alloc", wb1.addFunc(tAlloc1, opI32Const(2048)))
	wb1.addExportFunc("dealloc", wb1.addFunc(tDealloc1, d1Body.Bytes()))
	wb1.addExportFunc("on_workspace_hook", wb1.addFunc(tEntry1, opI64Const((int64(256)<<32)|14)))

	if err := eng.LoadPlugin(ctx, PluginSpec{
		PluginID:  "dealloc-1arg",
		WasmBytes: wb1.build(),
	}); err != nil {
		t.Fatalf("load dealloc-1arg: %v", err)
	}
	if _, err := eng.EvaluateHook(ctx, "dealloc-1arg", plugin.HookRequest{Stage: plugin.HookPreToolUse}); err != nil {
		t.Fatalf("evaluate dealloc-1arg: %v", err)
	}
	if len(logs) != 1 || logs[0] != "dealloc-1arg:info:dealloc1" {
		t.Fatalf("expected 1-arg dealloc log, got %v", logs)
	}

	// 3. Guest exercising host_kv_put -> host_kv_get -> host_kv_delete -> host_http_request.
	putJSON := []byte(`{"collection":"state","key":"k1","value":"aGVsbG8="}`)
	getJSON := []byte(`{"collection":"state","key":"k1"}`)
	httpOKJSON := []byte(`{"method":"GET","url":"` + srv.URL + `/ok"}`)
	httpCredRedirJSON := []byte(`{"method":"GET","url":"` + srv.URL + `/redirect-cred"}`)

	buildHostOpsWasm := func(httpPayload []byte) []byte {
		var wb wasmBuilder
		tA := wb.addType([]byte{valI32}, []byte{valI32})
		tE := wb.addType([]byte{valI32, valI32}, []byte{valI64})
		t4 := wb.addType([]byte{valI32, valI32, valI32, valI32}, []byte{valI32})
		t2 := wb.addType([]byte{valI32, valI32}, []byte{valI32})

		fnPut := wb.addImportFunc(HostModuleName, "host_kv_put", t4)
		fnGet := wb.addImportFunc(HostModuleName, "host_kv_get", t4)
		fnDel := wb.addImportFunc(HostModuleName, "host_kv_delete", t2)
		fnHTTP := wb.addImportFunc(HostModuleName, "host_http_request", t4)

		wb.addData(256, putJSON)
		wb.addData(512, getJSON)
		wb.addData(768, httpPayload)

		// Put, then Get, then Delete, then HTTP request; return HTTP rc as 4-byte i32 stored at 4096.
		var body bytes.Buffer
		// host_kv_put(256, len, 4096, 1024)
		body.Write(opI32Const(256))
		body.Write(opI32Const(int32(len(putJSON))))
		body.Write(opI32Const(4096))
		body.Write(opI32Const(1024))
		body.Write(opCall(fnPut))
		body.WriteByte(0x1a)
		// host_kv_get(512, len, 5120, 1024)
		body.Write(opI32Const(512))
		body.Write(opI32Const(int32(len(getJSON))))
		body.Write(opI32Const(5120))
		body.Write(opI32Const(1024))
		body.Write(opCall(fnGet))
		body.WriteByte(0x1a)
		// host_kv_delete(512, len)
		body.Write(opI32Const(512))
		body.Write(opI32Const(int32(len(getJSON))))
		body.Write(opCall(fnDel))
		body.WriteByte(0x1a)
		// host_http_request(768, len, 8192, 4096) -> store return code in i32 at offset 1024, or return out bytes if >=0
		// Store HTTP rc at linear memory addr 64 (4 bytes little-endian) and return slice (64, 4).
		body.Write(opI32Const(64))
		body.Write(opI32Const(768))
		body.Write(opI32Const(int32(len(httpPayload))))
		body.Write(opI32Const(8192))
		body.Write(opI32Const(4096))
		body.Write(opCall(fnHTTP))
		body.Write([]byte{0x36, 0x02, 0x00}) // i32.store align=4 offset=0
		body.Write(opI64Const((int64(64) << 32) | 4))

		wb.addExportMemory("memory")
		wb.addExportFunc("alloc", wb.addFunc(tA, opI32Const(2048)))
		wb.addExportFunc("run_ops", wb.addFunc(tE, body.Bytes()))
		return wb.build()
	}

	allowPriv := true
	if err := eng.LoadPlugin(ctx, PluginSpec{
		PluginID:           "host-ops-ok",
		WasmBytes:          buildHostOpsWasm(httpOKJSON),
		GrantedPermissions: []plugin.Permission{plugin.PermKVStorage, plugin.PermHTTPOutbound},
		AllowedHosts:       []string{"*"},
		AllowPrivateHosts:  &allowPriv,
	}); err != nil {
		t.Fatalf("load host-ops-ok: %v", err)
	}
	outOK, err := eng.Call(ctx, "host-ops-ok", "run_ops", []byte(`{}`))
	if err != nil {
		t.Fatalf("call host-ops-ok: %v", err)
	}
	rcOK := int32(uint32(outOK[0]) | uint32(outOK[1])<<8 | uint32(outOK[2])<<16 | uint32(outOK[3])<<24)
	if rcOK <= 0 {
		t.Fatalf("expected positive HTTP response byte length, got rc=%d", rcOK)
	}
	if _, _, found, _ := cb.KVGet(ctx, "host-ops-ok", "state", "k1"); found {
		t.Fatalf("expected host_kv_delete to remove state/k1")
	}

	// Redirect to credentialed URL must return ErrCodeHostBlocked (-5), not ErrCodeInternal (-6).
	if err := eng.LoadPlugin(ctx, PluginSpec{
		PluginID:           "host-ops-cred-redir",
		WasmBytes:          buildHostOpsWasm(httpCredRedirJSON),
		GrantedPermissions: []plugin.Permission{plugin.PermKVStorage, plugin.PermHTTPOutbound},
		AllowedHosts:       []string{"*"},
		AllowPrivateHosts:  &allowPriv,
	}); err != nil {
		t.Fatalf("load host-ops-cred-redir: %v", err)
	}
	outRedir, err := eng.Call(ctx, "host-ops-cred-redir", "run_ops", []byte(`{}`))
	if err != nil {
		t.Fatalf("call host-ops-cred-redir: %v", err)
	}
	rcRedir := int32(uint32(outRedir[0]) | uint32(outRedir[1])<<8 | uint32(outRedir[2])<<16 | uint32(outRedir[3])<<24)
	if rcRedir != ErrCodeHostBlocked {
		t.Fatalf("redirect to credentialed URL rc = %d, want ErrCodeHostBlocked (%d)", rcRedir, ErrCodeHostBlocked)
	}
}

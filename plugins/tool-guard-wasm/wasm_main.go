//go:build wasip1 && wasm

package main

import (
	"encoding/json"
	"unsafe"
)

//go:wasmimport mycode host_log
func hostLog(lvlPtr, lvlLen, msgPtr, msgLen uint32) int32

//go:wasmimport mycode host_config_get
func hostConfigGet(keyPtr, keyLen, outPtr, outCap uint32) int32

// pinned keeps guest buffers alive in linear memory across host reads/writes.
var (
	pinned  = map[uint32][]byte{}
	lastOut []byte
)

//go:wasmexport alloc
func alloc(size uint32) uint32 {
	if size == 0 {
		size = 1
	}
	buf := make([]byte, size)
	ptr := uint32(uintptr(unsafe.Pointer(&buf[0])))
	pinned[ptr] = buf
	return ptr
}

//go:wasmexport dealloc
func dealloc(ptr, _ uint32) {
	delete(pinned, ptr)
}

func readGuestBytes(ptr, length uint32) []byte {
	if ptr == 0 || length == 0 {
		return nil
	}
	raw := unsafe.Slice((*byte)(unsafe.Pointer(uintptr(ptr))), length)
	cp := make([]byte, length)
	copy(cp, raw)
	return cp
}

func packOutput(data []byte, isErr bool) uint64 {
	if len(data) == 0 {
		if isErr {
			return uint64(1) << 63
		}
		return 0
	}
	lastOut = make([]byte, len(data))
	copy(lastOut, data)
	ptr := uint32(uintptr(unsafe.Pointer(&lastOut[0])))
	packed := (uint64(ptr&0x7fffffff) << 32) | uint64(uint32(len(lastOut)))
	if isErr {
		packed |= uint64(1) << 63
	}
	return packed
}

func logMsg(level, msg string) {
	if level == "" || msg == "" {
		return
	}
	lb := []byte(level)
	mb := []byte(msg)
	_ = hostLog(
		uint32(uintptr(unsafe.Pointer(&lb[0]))), uint32(len(lb)),
		uint32(uintptr(unsafe.Pointer(&mb[0]))), uint32(len(mb)),
	)
}

func loadHostConfig() GuardConfig {
	buf := make([]byte, 16384)
	dummy := byte(0)
	n := hostConfigGet(
		uint32(uintptr(unsafe.Pointer(&dummy))), 0,
		uint32(uintptr(unsafe.Pointer(&buf[0]))), uint32(len(buf)),
	)
	if n <= 0 {
		return defaultGuardConfig()
	}
	var raw map[string]any
	if err := json.Unmarshal(buf[:n], &raw); err != nil {
		return defaultGuardConfig()
	}
	return parseGuardConfig(raw)
}

//go:wasmexport on_workspace_hook
func onWorkspaceHook(inPtr, inLen uint32) uint64 {
	raw := readGuestBytes(inPtr, inLen)
	var req HookRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return packOutput([]byte("decode hook request: "+err.Error()), true)
	}
	cfg := loadHostConfig()
	dec := EvaluateHook(req, cfg)
	if !dec.Allow {
		logMsg("warn", "blocked "+req.Stage+": "+dec.BlockCode)
	} else if len(dec.Annotations) > 0 {
		logMsg("info", "annotated "+req.Stage+": "+dec.Annotations[0])
	}
	out, err := json.Marshal(dec)
	if err != nil {
		return packOutput([]byte("encode hook decision: "+err.Error()), true)
	}
	return packOutput(out, false)
}

//go:wasmexport render_ui_view
func renderUIView(inPtr, inLen uint32) uint64 {
	raw := readGuestBytes(inPtr, inLen)
	var req ViewRequest
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &req); err != nil {
			return packOutput([]byte("decode view request: "+err.Error()), true)
		}
	}
	cfg := loadHostConfig()
	resp := RenderUIView(req, cfg)
	out, err := json.Marshal(resp)
	if err != nil {
		return packOutput([]byte("encode ui response: "+err.Error()), true)
	}
	return packOutput(out, false)
}

//go:wasmexport handle_ui_event
func handleUIEvent(inPtr, inLen uint32) uint64 {
	raw := readGuestBytes(inPtr, inLen)
	var ev UIEvent
	if err := json.Unmarshal(raw, &ev); err != nil {
		return packOutput([]byte("decode ui event: "+err.Error()), true)
	}
	cfg := loadHostConfig()
	resp := HandleUIEvent(ev, cfg)
	out, err := json.Marshal(resp)
	if err != nil {
		return packOutput([]byte("encode ui event response: "+err.Error()), true)
	}
	return packOutput(out, false)
}

func main() {}

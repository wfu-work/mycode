//go:build windows

package process

import "syscall"

const (
	esContinuous     = 0x80000000
	esSystemRequired = 0x00000001
)

var (
	kernel32DLL             = syscall.NewLazyDLL("kernel32.dll")
	procSetThreadExecState  = kernel32DLL.NewProc("SetThreadExecutionState")
)

func startPlatformSleepInhibitor() (func(), error) {
	_, _, _ = procSetThreadExecState.Call(uintptr(esContinuous | esSystemRequired))
	return func() {
		_, _, _ = procSetThreadExecState.Call(uintptr(esContinuous))
	}, nil
}

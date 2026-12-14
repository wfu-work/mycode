//go:build windows

package sidecar

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modKernel32RSS              = windows.NewLazySystemDLL("kernel32.dll")
	procK32GetProcessMemoryInfo = modKernel32RSS.NewProc("K32GetProcessMemoryInfo")
)

type processMemoryCounters struct {
	CB                         uint32
	PageFaultCount             uint32
	PeakWorkingSetSize         uintptr
	WorkingSetSize             uintptr
	QuotaPeakPagedPoolUsage    uintptr
	QuotaPagedPoolUsage        uintptr
	QuotaPeakNonPagedPoolUsage uintptr
	QuotaNonPagedPoolUsage     uintptr
	PagefileUsage              uintptr
	PeakPagefileUsage          uintptr
}

// sampleProcessRSS queries WorkingSetSize (RSS equivalent) in bytes via native
// Windows K32GetProcessMemoryInfo (zero CGO, zero subprocess).
func sampleProcessRSS(pid int) int64 {
	if pid <= 0 {
		return 0
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(h)

	var pmc processMemoryCounters
	pmc.CB = uint32(unsafe.Sizeof(pmc))
	r1, _, _ := procK32GetProcessMemoryInfo.Call(
		uintptr(h),
		uintptr(unsafe.Pointer(&pmc)),
		uintptr(pmc.CB),
	)
	if r1 == 0 {
		return 0
	}
	return int64(pmc.WorkingSetSize)
}

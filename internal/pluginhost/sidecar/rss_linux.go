//go:build linux

package sidecar

import (
	"os"
	"strconv"
	"strings"
)

// sampleProcessRSS reads resident physical memory (RSS) in bytes from /proc/<pid>/statm
// with /proc/<pid>/status VmRSS fallback (zero CGO, zero subprocess).
func sampleProcessRSS(pid int) int64 {
	if pid <= 0 {
		return 0
	}
	pidStr := strconv.Itoa(pid)
	if raw, err := os.ReadFile("/proc/" + pidStr + "/statm"); err == nil {
		fields := strings.Fields(string(raw))
		if len(fields) >= 2 {
			if pages, err := strconv.ParseInt(fields[1], 10, 64); err == nil && pages > 0 {
				return pages * int64(os.Getpagesize())
			}
		}
	}
	if raw, err := os.ReadFile("/proc/" + pidStr + "/status"); err == nil {
		for _, line := range strings.Split(string(raw), "\n") {
			if strings.HasPrefix(line, "VmRSS:") {
				fields := strings.Fields(line)
				if len(fields) >= 2 {
					if kib, err := strconv.ParseInt(fields[1], 10, 64); err == nil && kib > 0 {
						return kib * 1024
					}
				}
			}
		}
	}
	return 0
}

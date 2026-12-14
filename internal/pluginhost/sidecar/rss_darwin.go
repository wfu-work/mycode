//go:build darwin

package sidecar

import (
	"bytes"
	"context"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// sampleProcessRSS returns the resident physical memory (RSS) in bytes for pid
// using macOS's built-in /bin/ps (zero CGO, bounded timeout).
func sampleProcessRSS(pid int) int64 {
	if pid <= 0 {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()

	cmd := exec.CommandContext(ctx, "/bin/ps", "-o", "rss=", "-p", strconv.Itoa(pid))
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return 0
	}
	fields := strings.Fields(out.String())
	if len(fields) == 0 {
		return 0
	}
	kib, err := strconv.ParseInt(fields[0], 10, 64)
	if err != nil || kib <= 0 {
		return 0
	}
	return kib * 1024
}

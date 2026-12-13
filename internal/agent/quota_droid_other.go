//go:build !windows

package agent

import (
	"context"
	"runtime"
	"time"
)

const droidKeychainReadTimeout = 5 * time.Second

func (s quotaSource) readDroidSecureKey(ctx context.Context, account string) []byte {
	if runtime.GOOS != "darwin" || s.run == nil {
		return nil
	}
	keyCtx, cancel := context.WithTimeout(ctx, droidKeychainReadTimeout)
	defer cancel()
	raw, err := s.run(keyCtx, "/usr/bin/security", nil, "find-generic-password", "-s", droidKeychainService, "-a", account, "-w")
	if err != nil {
		return nil
	}
	return decodeDroidAESKey(raw)
}

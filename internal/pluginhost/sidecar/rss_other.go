//go:build !darwin && !linux && !windows

package sidecar

func sampleProcessRSS(int) int64 {
	return 0
}

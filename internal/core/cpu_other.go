//go:build !darwin && !linux && !windows && !freebsd

package core

func processCPU() int64 { return -1 }

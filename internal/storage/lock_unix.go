//go:build darwin || linux || freebsd || openbsd || netbsd || dragonfly || illumos

package storage

import (
	"os"

	"golang.org/x/sys/unix"
)

func lock(f *os.File) error { return unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) }

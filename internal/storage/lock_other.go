//go:build !(darwin || linux || freebsd || openbsd || netbsd || dragonfly || illumos || windows)

package storage

import "os"

func lock(*os.File) error { return os.ErrInvalid }

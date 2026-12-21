package core

import "syscall"

func processCPU() int64 {
	h, err := syscall.GetCurrentProcess()
	if err != nil {
		return -1
	}
	var created, exit, k, u syscall.Filetime
	if syscall.GetProcessTimes(h, &created, &exit, &k, &u) != nil {
		return -1
	}
	return ((int64(k.HighDateTime)<<32 | int64(k.LowDateTime)) + (int64(u.HighDateTime)<<32 | int64(u.LowDateTime))) * 100
}

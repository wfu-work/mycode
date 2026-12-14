//go:build !darwin

package main

import "time"

func probeMacOSPermissions(_ bool) PermissionStatus {
	return PermissionStatus{
		Supported: false,
		CheckedAt: time.Now().UTC(),
		Note:      "Computer Use is currently supported on macOS only.",
	}
}

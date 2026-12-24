//go:build !unix

package main

import "os/exec"

// CommandContext terminates the direct process on these platforms.
func setupCancel(cmd *exec.Cmd) {}

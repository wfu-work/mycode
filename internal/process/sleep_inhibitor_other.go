//go:build !windows

package process

import (
	"os"
	"os/exec"
	"runtime"
	"strconv"
)

func startPlatformSleepInhibitor() (func(), error) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		bin, err := exec.LookPath("caffeinate")
		if err != nil {
			return func() {}, nil
		}
		// -i prevents idle sleep; -w <pid> ensures macOS releases the assertion
		// automatically even if MyCode exits unexpectedly.
		cmd = exec.Command(bin, "-i", "-w", strconv.Itoa(os.Getpid()))
	default:
		bin, err := exec.LookPath("systemd-inhibit")
		if err != nil {
			return func() {}, nil
		}
		cmd = exec.Command(bin,
			"--what=idle",
			"--who=MyCode",
			"--why=Agent task running",
			"--mode=block",
			"sleep", "86400",
		)
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}, nil
}

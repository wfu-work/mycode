//go:build darwin

package remote

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

func (c *DesktopClient) launch(ctx context.Context) error {
	if err := privateDesktopDirectory(c.root); err != nil {
		return err
	}
	label := desktopLaunchLabel(c.root)
	target := fmt.Sprintf("gui/%d", os.Getuid())
	plist := filepath.Join(c.root, "LaunchAgent.plist")
	data := renderDesktopLaunchPlist(label, c.executable, c.root)
	prevBytes, _ := os.ReadFile(plist)
	plistChanged := string(prevBytes) != data
	if err := os.WriteFile(plist, []byte(data), 0600); err != nil {
		return err
	}
	// If the binary path changed while no background daemon is alive (ping
	// already failed in ensure), unload any stale LaunchAgent registration so
	// bootstrap picks up the updated ProgramArguments immediately.
	if plistChanged && c.ping(ctx) != nil {
		_ = exec.CommandContext(ctx, "/bin/launchctl", "bootout", target+"/"+label).Run()
	}
	cmd := exec.CommandContext(ctx, "/bin/launchctl", "bootstrap", target, plist)
	if output, err := cmd.CombinedOutput(); err != nil {
		// A previous MyCode instance may already have registered the job. Without
		// -k, kickstart preserves any agent tasks in the existing process.
		restart := exec.CommandContext(ctx, "/bin/launchctl", "kickstart", target+"/"+label)
		restartOutput, kickErr := restart.CombinedOutput()
		if kickErr != nil && c.ping(ctx) != nil {
			// Last resort when an earlier registration points to a removed binary:
			// remove the stale label (only because ping failed) and re-bootstrap.
			_ = exec.CommandContext(ctx, "/bin/launchctl", "bootout", target+"/"+label).Run()
			retry := exec.CommandContext(ctx, "/bin/launchctl", "bootstrap", target, plist)
			if retryOutput, retryErr := retry.CombinedOutput(); retryErr != nil && c.ping(ctx) != nil {
				return fmt.Errorf("start MyCode background service: %s%s%s%w", output, restartOutput, retryOutput, retryErr)
			}
		}
	}
	return nil
}

package process

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const macLaunchAgentLabel = "com.mycode.desktop"

// SetLaunchAtLogin enables or disables automatic startup of MyCode when the
// current user signs in, using platform-native zero-CGO mechanisms:
//   - macOS: ~/Library/LaunchAgents/com.mycode.desktop.plist
//   - Linux: $XDG_CONFIG_HOME/autostart/mycode.desktop
//   - Windows: %APPDATA%\Microsoft\Windows\Start Menu\Programs\Startup\MyCode.cmd
func SetLaunchAtLogin(enabled bool, execPath string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	if strings.TrimSpace(execPath) == "" {
		if exe, exeErr := os.Executable(); exeErr == nil {
			execPath = exe
		}
	}
	return setLaunchAtLoginAt(runtime.GOOS, home, os.Getenv("XDG_CONFIG_HOME"), os.Getenv("APPDATA"), execPath, enabled)
}

// IsLaunchAtLoginEnabled reports whether the current user's autostart entry exists.
func IsLaunchAtLoginEnabled() bool {
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	p := launchAtLoginPath(runtime.GOOS, home, os.Getenv("XDG_CONFIG_HOME"), os.Getenv("APPDATA"))
	if p == "" {
		return false
	}
	_, err = os.Stat(p)
	return err == nil
}

func launchAtLoginPath(goos, homeDir, xdgConfigHome, appDataDir string) string {
	switch goos {
	case "darwin":
		if homeDir == "" {
			return ""
		}
		return filepath.Join(homeDir, "Library", "LaunchAgents", macLaunchAgentLabel+".plist")
	case "windows":
		base := strings.TrimSpace(appDataDir)
		if base == "" && homeDir != "" {
			base = filepath.Join(homeDir, "AppData", "Roaming")
		}
		if base == "" {
			return ""
		}
		return filepath.Join(base, "Microsoft", "Windows", "Start Menu", "Programs", "Startup", "MyCode.cmd")
	default:
		base := strings.TrimSpace(xdgConfigHome)
		if base == "" && homeDir != "" {
			base = filepath.Join(homeDir, ".config")
		}
		if base == "" {
			return ""
		}
		return filepath.Join(base, "autostart", "mycode.desktop")
	}
}

func setLaunchAtLoginAt(goos, homeDir, xdgConfigHome, appDataDir, execPath string, enabled bool) error {
	target := launchAtLoginPath(goos, homeDir, xdgConfigHome, appDataDir)
	if target == "" {
		return fmt.Errorf("cannot resolve autostart path for %s", goos)
	}
	if !enabled {
		if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	execPath = strings.TrimSpace(execPath)
	if execPath == "" {
		return fmt.Errorf("missing executable path for launch at login")
	}
	if abs, err := filepath.Abs(execPath); err == nil {
		execPath = abs
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	var content string
	switch goos {
	case "darwin":
		escaped := xmlEscape(execPath)
		content = fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>%s</string>
	<key>ProgramArguments</key>
	<array>
		<string>%s</string>
	</array>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<false/>
</dict>
</plist>
`, macLaunchAgentLabel, escaped)
	case "windows":
		content = fmt.Sprintf("@echo off\r\nstart \"\" \"%s\"\r\n", strings.ReplaceAll(execPath, `"`, `""`))
	default:
		content = fmt.Sprintf(`[Desktop Entry]
Type=Application
Name=MyCode
Exec=%q
X-GNOME-Autostart-enabled=true
`, execPath)
	}
	return os.WriteFile(target, []byte(content), 0o644)
}

func xmlEscape(s string) string {
	return strings.NewReplacer(
		"&", "&amp;",
		"<", "&lt;",
		">", "&gt;",
		`"`, "&quot;",
		"'", "&apos;",
	).Replace(s)
}

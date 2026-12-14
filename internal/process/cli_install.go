package process

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// CLIInstallStatus describes whether the `mycode` CLI entrypoint is installed
// in a standard PATH directory.
type CLIInstallStatus struct {
	Installed  bool
	LinkPath   string
	TargetPath string
	InPATH     bool
}

// InspectCLIInstall inspects standard candidate directories to report whether
// the `mycode` command is installed.
func InspectCLIInstall(execPath string) CLIInstallStatus {
	home, _ := os.UserHomeDir()
	return inspectCLIInstallAt(runtime.GOOS, cliCandidateDirs(runtime.GOOS, home, os.Getenv("LOCALAPPDATA")), os.Getenv("PATH"), execPath)
}

// InstallCLI installs a symlink (Unix) or .cmd shim (Windows) pointing to
// execPath in the first writable standard PATH directory.
func InstallCLI(execPath string) (string, error) {
	if strings.TrimSpace(execPath) == "" {
		var err error
		execPath, err = os.Executable()
		if err != nil {
			return "", err
		}
	}
	home, _ := os.UserHomeDir()
	return installCLIAt(runtime.GOOS, cliCandidateDirs(runtime.GOOS, home, os.Getenv("LOCALAPPDATA")), execPath)
}

// UninstallCLI removes any MyCode CLI symlink/shim from standard directories.
func UninstallCLI() error {
	home, _ := os.UserHomeDir()
	return uninstallCLIAt(runtime.GOOS, cliCandidateDirs(runtime.GOOS, home, os.Getenv("LOCALAPPDATA")))
}

func cliCandidateDirs(goos, homeDir, localAppData string) []string {
	switch goos {
	case "windows":
		base := strings.TrimSpace(localAppData)
		if base == "" && homeDir != "" {
			base = filepath.Join(homeDir, "AppData", "Local")
		}
		if base == "" {
			return nil
		}
		return []string{filepath.Join(base, "MyCode", "bin")}
	default:
		dirs := []string{"/usr/local/bin"}
		if homeDir != "" {
			dirs = append(dirs, filepath.Join(homeDir, ".local", "bin"))
		}
		return dirs
	}
}

func cliLinkName(goos string) string {
	if goos == "windows" {
		return "mycode.cmd"
	}
	return "mycode"
}

func inspectCLIInstallAt(goos string, dirs []string, pathEnv, execPath string) CLIInstallStatus {
	name := cliLinkName(goos)
	for _, dir := range dirs {
		if strings.TrimSpace(dir) == "" {
			continue
		}
		cand := filepath.Join(dir, name)
		fi, err := os.Lstat(cand)
		if err != nil {
			continue
		}
		target := cand
		if fi.Mode()&os.ModeSymlink != 0 {
			if dest, rerr := os.Readlink(cand); rerr == nil {
				target = dest
			}
		} else if goos == "windows" {
			target = execPath
		}
		return CLIInstallStatus{
			Installed:  true,
			LinkPath:   cand,
			TargetPath: target,
			InPATH:     dirInPathList(dir, pathEnv),
		}
	}
	return CLIInstallStatus{}
}

func installCLIAt(goos string, dirs []string, execPath string) (string, error) {
	execPath = strings.TrimSpace(execPath)
	if execPath == "" {
		return "", fmt.Errorf("empty executable path")
	}
	if abs, err := filepath.Abs(execPath); err == nil {
		execPath = abs
	}
	name := cliLinkName(goos)
	var lastErr error
	for _, dir := range dirs {
		if strings.TrimSpace(dir) == "" {
			continue
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			lastErr = err
			continue
		}
		linkPath := filepath.Join(dir, name)
		if goos == "windows" {
			shim := fmt.Sprintf("@echo off\r\n\"%s\" %%*\r\n", strings.ReplaceAll(execPath, `"`, `""`))
			if err := os.WriteFile(linkPath, []byte(shim), 0o644); err != nil {
				lastErr = err
				continue
			}
			return linkPath, nil
		}
		// Replace an existing symlink (or fail softly on a non-symlink file and try next dir).
		if fi, err := os.Lstat(linkPath); err == nil {
			if fi.Mode()&os.ModeSymlink == 0 {
				lastErr = fmt.Errorf("%s already exists and is not a symlink", linkPath)
				continue
			}
			if err := os.Remove(linkPath); err != nil {
				lastErr = err
				continue
			}
		}
		if err := os.Symlink(execPath, linkPath); err != nil {
			lastErr = err
			continue
		}
		return linkPath, nil
	}
	if lastErr != nil {
		return "", lastErr
	}
	return "", fmt.Errorf("no writable PATH directory found")
}

func uninstallCLIAt(goos string, dirs []string) error {
	name := cliLinkName(goos)
	var lastErr error
	for _, dir := range dirs {
		if strings.TrimSpace(dir) == "" {
			continue
		}
		linkPath := filepath.Join(dir, name)
		fi, err := os.Lstat(linkPath)
		if err != nil {
			continue
		}
		if goos != "windows" && fi.Mode()&os.ModeSymlink == 0 {
			continue
		}
		if err := os.Remove(linkPath); err != nil && !os.IsNotExist(err) {
			lastErr = err
		}
	}
	return lastErr
}

func dirInPathList(dir, pathEnv string) bool {
	cleanDir := filepath.Clean(dir)
	for _, entry := range filepath.SplitList(pathEnv) {
		if strings.TrimSpace(entry) == "" {
			continue
		}
		if filepath.Clean(entry) == cleanDir {
			return true
		}
	}
	return false
}

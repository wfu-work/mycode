package config

import (
	"os"
	"path/filepath"
	"strings"
)

const (
	// EnvHome overrides MyCode's persistent data/config directory.
	// Useful for side-by-side profiles, CI isolation, and headless containers.
	EnvHome = "MYCODE_HOME"

	// EnvDev isolates local development runs into a separate `mycode-dev`
	// data directory so dev builds never clobber production sessions or auth state.
	EnvDev = "MYCODE_DEV"
)

// IsDevMode reports whether MYCODE_DEV is enabled in the process environment.
func IsDevMode() bool {
	return isDevModeValue(os.Getenv(EnvDev))
}

// HasIsolatedHome reports whether MYCODE_HOME or MYCODE_DEV overrides the
// standard production data directory.
func HasIsolatedHome() bool {
	return strings.TrimSpace(os.Getenv(EnvHome)) != "" || IsDevMode()
}

func isDevModeValue(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// DataDir returns MyCode's persistent configuration and state directory.
//
// Resolution order:
//  1. $MYCODE_HOME (with leading `~` expanded against the user's home directory).
//  2. <os.UserConfigDir()>/mycode-dev when MYCODE_DEV is truthy (1/true/yes/on).
//  3. <os.UserConfigDir()>/mycode (default production directory).
func DataDir() (string, error) {
	return resolveDataDir(os.Getenv, os.UserConfigDir, os.UserHomeDir)
}

func resolveDataDir(
	getenv func(string) string,
	userConfigDir func() (string, error),
	userHomeDir func() (string, error),
) (string, error) {
	if custom := strings.TrimSpace(getenv(EnvHome)); custom != "" {
		expanded, err := expandHomePath(custom, userHomeDir)
		if err != nil {
			return "", err
		}
		if abs, err := filepath.Abs(expanded); err == nil {
			return abs, nil
		}
		return filepath.Clean(expanded), nil
	}

	dir, err := userConfigDir()
	if err != nil {
		return "", err
	}
	sub := "mycode"
	if isDevModeValue(getenv(EnvDev)) {
		sub = "mycode-dev"
	}
	return filepath.Join(dir, sub), nil
}

func expandHomePath(p string, userHomeDir func() (string, error)) (string, error) {
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		home, err := userHomeDir()
		if err != nil {
			return "", err
		}
		if p == "~" {
			return home, nil
		}
		return filepath.Join(home, p[2:]), nil
	}
	return p, nil
}

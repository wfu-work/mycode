package config

import (
	"path/filepath"
	"testing"
)

func TestDataDirAndDefaultPathIsolation(t *testing.T) {
	t.Run("explicit MYCODE_HOME overrides everything", func(t *testing.T) {
		custom := filepath.Join(t.TempDir(), "custom-mycode")
		t.Setenv(EnvHome, custom)
		t.Setenv(EnvDev, "1")

		dir, err := DataDir()
		if err != nil {
			t.Fatalf("DataDir: %v", err)
		}
		if dir != custom {
			t.Fatalf("DataDir() = %q, want %q", dir, custom)
		}
		if !HasIsolatedHome() {
			t.Fatalf("expected HasIsolatedHome() == true")
		}
		p, err := DefaultPath()
		if err != nil {
			t.Fatalf("DefaultPath: %v", err)
		}
		if want := filepath.Join(custom, "preferences.json"); p != want {
			t.Fatalf("DefaultPath() = %q, want %q", p, want)
		}
	})

	t.Run("MYCODE_HOME expands tilde prefix", func(t *testing.T) {
		fakeHome := t.TempDir()
		dir, err := resolveDataDir(
			func(k string) string {
				if k == EnvHome {
					return "~/.mycode-profile"
				}
				return ""
			},
			func() (string, error) { return "/unused", nil },
			func() (string, error) { return fakeHome, nil },
		)
		if err != nil {
			t.Fatalf("resolveDataDir: %v", err)
		}
		if want := filepath.Join(fakeHome, ".mycode-profile"); dir != want {
			t.Fatalf("resolveDataDir() = %q, want %q", dir, want)
		}
	})

	t.Run("MYCODE_DEV isolates into mycode-dev", func(t *testing.T) {
		fakeCfg := t.TempDir()
		dir, err := resolveDataDir(
			func(k string) string {
				if k == EnvDev {
					return "true"
				}
				return ""
			},
			func() (string, error) { return fakeCfg, nil },
			func() (string, error) { return fakeCfg, nil },
		)
		if err != nil {
			t.Fatalf("resolveDataDir: %v", err)
		}
		if want := filepath.Join(fakeCfg, "mycode-dev"); dir != want {
			t.Fatalf("resolveDataDir() = %q, want %q", dir, want)
		}
	})

	t.Run("default production path stays under mycode", func(t *testing.T) {
		fakeCfg := t.TempDir()
		dir, err := resolveDataDir(
			func(string) string { return "" },
			func() (string, error) { return fakeCfg, nil },
			func() (string, error) { return fakeCfg, nil },
		)
		if err != nil {
			t.Fatalf("resolveDataDir: %v", err)
		}
		if want := filepath.Join(fakeCfg, "mycode"); dir != want {
			t.Fatalf("resolveDataDir() = %q, want %q", dir, want)
		}
	})
}

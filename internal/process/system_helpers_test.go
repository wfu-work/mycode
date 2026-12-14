package process

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
)

func TestLaunchAtLoginCrossPlatform(t *testing.T) {
	for _, goos := range []string{"darwin", "linux", "windows"} {
		t.Run(goos, func(t *testing.T) {
			home := t.TempDir()
			xdg := filepath.Join(home, "xdg")
			appData := filepath.Join(home, "appdata")
			exe := filepath.Join(home, "MyCode")

			if err := setLaunchAtLoginAt(goos, home, xdg, appData, exe, true); err != nil {
				t.Fatalf("enable launch at login (%s): %v", goos, err)
			}
			p := launchAtLoginPath(goos, home, xdg, appData)
			data, err := os.ReadFile(p)
			if err != nil {
				t.Fatalf("read autostart file %s: %v", p, err)
			}
			if !strings.Contains(string(data), "MyCode") {
				t.Fatalf("unexpected autostart content: %s", data)
			}

			if err := setLaunchAtLoginAt(goos, home, xdg, appData, exe, false); err != nil {
				t.Fatalf("disable launch at login (%s): %v", goos, err)
			}
			if _, err := os.Stat(p); !os.IsNotExist(err) {
				t.Fatalf("expected autostart file removed, stat err=%v", err)
			}
		})
	}
}

func TestSleepInhibitorLifecycle(t *testing.T) {
	var starts, stops atomic.Int32
	inh := NewSleepInhibitorWithHook(func() (func(), error) {
		starts.Add(1)
		return func() { stops.Add(1) }, nil
	})
	inh.SetActive(true)
	inh.SetActive(true) // idempotent
	if !inh.Active() || starts.Load() != 1 || stops.Load() != 0 {
		t.Fatalf("expected single start, got active=%v starts=%d stops=%d", inh.Active(), starts.Load(), stops.Load())
	}
	inh.SetActive(false)
	inh.SetActive(false) // idempotent
	if inh.Active() || starts.Load() != 1 || stops.Load() != 1 {
		t.Fatalf("expected single stop, got active=%v starts=%d stops=%d", inh.Active(), starts.Load(), stops.Load())
	}
	inh.SetActive(true)
	inh.Close()
	if inh.Active() || starts.Load() != 2 || stops.Load() != 2 {
		t.Fatalf("expected close to release, got active=%v starts=%d stops=%d", inh.Active(), starts.Load(), stops.Load())
	}
}

func TestCLIInstallInspectUninstall(t *testing.T) {
	tmp := t.TempDir()
	binDir := filepath.Join(tmp, "bin")
	fakeExe := filepath.Join(tmp, "mycode-app")
	if err := os.WriteFile(fakeExe, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	goos := runtime.GOOS
	st := inspectCLIInstallAt(goos, []string{binDir}, binDir, fakeExe)
	if st.Installed {
		t.Fatalf("expected not installed initially: %+v", st)
	}

	link, err := installCLIAt(goos, []string{binDir}, fakeExe)
	if err != nil {
		t.Fatalf("installCLIAt: %v", err)
	}
	st = inspectCLIInstallAt(goos, []string{binDir}, binDir, fakeExe)
	if !st.Installed || st.LinkPath != link || !st.InPATH {
		t.Fatalf("unexpected installed status: %+v", st)
	}

	if err := uninstallCLIAt(goos, []string{binDir}); err != nil {
		t.Fatalf("uninstallCLIAt: %v", err)
	}
	st = inspectCLIInstallAt(goos, []string{binDir}, binDir, fakeExe)
	if st.Installed {
		t.Fatalf("expected uninstalled after removal: %+v", st)
	}
}

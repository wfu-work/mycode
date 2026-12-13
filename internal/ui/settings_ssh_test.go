package mycodeui

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"mycode/internal/config"
	"mycode/internal/sshremote"
)

func TestSettingsSSHAddImportProbePersistAndRemove(t *testing.T) {
	dir := t.TempDir()
	prefsPath := filepath.Join(dir, "preferences.json")
	sshCfgPath := filepath.Join(dir, "ssh_config")
	if err := os.WriteFile(sshCfgPath, []byte("Host ml-node\n  HostName 10.0.0.42\n  User ubuntu\n  Port 2222\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	app := NewApp()
	app.DisableLiveTerminal()
	app.sshConfigPath = sshCfgPath
	app.sshProbeFunc = func(_ context.Context, srv sshremote.Server) sshremote.RemoteProbe {
		return sshremote.RemoteProbe{Reachable: true, OS: "linux", Arch: "arm64"}
	}
	app.ApplyPreferences(prefsPath, config.Preferences{Onboarded: true, Locale: "en", ThemeMode: 1})

	// Reject argument injection.
	if err := app.AddSSHServer("-oProxyCommand=id"); err == nil {
		t.Fatalf("expected SSH injection host to be rejected")
	}

	// Quick add user@host:port.
	if err := app.AddSSHServer("dev@100.64.0.9:2200"); err != nil {
		t.Fatalf("AddSSHServer: %v", err)
	}
	if len(app.SSHServers) != 1 || app.SSHServers[0].User != "dev" || app.SSHServers[0].Port != 2200 {
		t.Fatalf("unexpected SSHServers after add: %+v", app.SSHServers)
	}

	// Import ~/.ssh/config.
	added, err := app.ImportSSHConfigServers()
	if err != nil || added != 1 || len(app.SSHServers) != 2 {
		t.Fatalf("ImportSSHConfigServers = %d, %v (total=%d)", added, err, len(app.SSHServers))
	}

	// Probe updates status cleanly.
	app.ProbeSSHServer(app.SSHServers[1].ID)
	if got := app.sshProbeStatus[app.SSHServers[1].ID]; got != "OK · linux/arm64" {
		t.Fatalf("probe status = %q, want OK · linux/arm64", got)
	}

	// Verify persistence round-trip.
	loaded, err := config.Load(prefsPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if len(loaded.SSHServers) != 2 {
		t.Fatalf("persisted SSHServers = %d, want 2", len(loaded.SSHServers))
	}

	// Remove one entry.
	app.RemoveSSHServer(app.SSHServers[0].ID)
	if len(app.SSHServers) != 1 {
		t.Fatalf("expected 1 SSHServer after remove, got %d", len(app.SSHServers))
	}
}

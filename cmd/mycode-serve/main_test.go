package main

import (
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"mycode/internal/config"
	"mycode/internal/storage"
)

func TestMyCodeServeBinaryCLI(t *testing.T) {
	binPath := filepath.Join(t.TempDir(), "mycode-serve")
	if runtime.GOOS == "windows" {
		binPath += ".exe"
	}
	build := exec.Command("go", "build", "-ldflags", "-X main.version=v1.2.3-test", "-o", binPath, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build cmd/mycode-serve: %v\n%s", err, out)
	}

	// Real subprocesses exercise path resolution, owner exclusion, migration
	// and export. Never let a binary test default to the developer's profile.
	home := t.TempDir()
	t.Setenv(config.EnvHome, home)
	prefsPath := filepath.Join(home, "preferences.json")
	profile := config.DefaultPreferences()
	profile.Threads = []config.SavedThread{{ID: "session", Messages: []config.SavedMessage{{ID: "test", Text: "retained"}}}}
	if err := storage.SaveSettings(prefsPath, profile); err != nil {
		t.Fatal(err)
	}
	owner, err := storage.Claim(prefsPath)
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(binPath, "workspace", "migrate").CombinedOutput()
	owner.Close()
	if err == nil || !strings.Contains(string(out), "cannot lock workspace") {
		t.Fatalf("second host bypassed profile lock: %s, %v", out, err)
	}
	if out, err := exec.Command(binPath, "workspace", "migrate").CombinedOutput(); err != nil {
		t.Fatalf("migrate: %s, %v", out, err)
	}
	saved, err := storage.Load(prefsPath)
	if err != nil || saved.WorkspaceRevision != 1 {
		t.Fatalf("migration missing: %v", err)
	}
	backup := filepath.Join(t.TempDir(), "exported")
	if out, err := exec.Command(binPath, "workspace", "export", "--out", backup).CombinedOutput(); err != nil {
		t.Fatalf("export: %s, %v", out, err)
	}
	exported, err := storage.Load(filepath.Join(backup, "preferences.json"))
	if err != nil || exported.WorkspaceRevision != 1 || len(exported.Threads) != 1 || len(exported.Threads[0].Messages) != 1 || exported.Threads[0].Messages[0].Text != "retained" {
		t.Fatalf("SQLite export: %v", err)
	}
	verOut, err := exec.Command(binPath, "--version").CombinedOutput()
	if err != nil {
		t.Fatalf("--version failed: %v\n%s", err, verOut)
	}
	if strings.TrimSpace(string(verOut)) != "mycode-serve v1.2.3-test" {
		t.Fatalf("unexpected --version output: %q", string(verOut))
	}

	for _, args := range [][]string{
		{"--print-launchd", "--addr", "127.0.0.1:9420", "--host-name", "HeadlessBox"},
		{"serve", "--print-launchd", "--addr", "127.0.0.1:9420", "--host-name", "HeadlessBox"},
	} {
		out, err := exec.Command(binPath, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%v failed: %v\n%s", args, err, out)
		}
		text := string(out)
		for _, want := range []string{"com.xiaoxi.mycode.serve", "127.0.0.1:9420", "HeadlessBox"} {
			if !strings.Contains(text, want) {
				t.Fatalf("%v output missing %q:\n%s", args, want, text)
			}
		}
	}

	workflowHelp, err := exec.Command(binPath, "workflow", "--help").CombinedOutput()
	if err != nil || !strings.Contains(string(workflowHelp), "workflow start") {
		t.Fatalf("workflow --help: %s, %v", workflowHelp, err)
	}

	relayHelpOut, err := exec.Command(binPath, "relay", "--help").CombinedOutput()
	if err != nil {
		t.Fatalf("relay --help failed: %v\n%s", err, relayHelpOut)
	}
	for _, want := range []string{"-addr", "-public-url", "-secret"} {
		if !strings.Contains(string(relayHelpOut), want) {
			t.Fatalf("relay --help missing %q:\n%s", want, string(relayHelpOut))
		}
	}
}

func TestMyCodeServeHasNoGUIDependencies(t *testing.T) {
	out, err := exec.Command("go", "list", "-f", `{{join .Deps "\n"}}`, ".").CombinedOutput()
	if err != nil {
		t.Fatalf("go list deps: %v\n%s", err, out)
	}
	for _, dep := range strings.Split(string(out), "\n") {
		dep = strings.TrimSpace(dep)
		if dep == "mycode/internal/ui" || dep == "mycode/internal/components" || dep == "github.com/egoist/mygo" || dep == "github.com/egoist/mygo/ui" {
			t.Fatalf("cmd/mycode-serve must not depend on GUI package %q", dep)
		}
	}
}

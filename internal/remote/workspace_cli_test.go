package remote

import (
	"os"
	"path/filepath"
	"testing"

	"mycode/internal/config"
)

func TestRunWorkspaceCLIBackupRestore(t *testing.T) {
	t.Setenv(config.EnvHome, t.TempDir())
	path, err := config.DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	p := config.DefaultPreferences()
	p.WorkspaceName = "offline"
	if err := config.Save(path, p); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	bak, out := filepath.Join(root, "archive"), filepath.Join(root, "restored")
	for _, args := range [][]string{{"backup"}, {"backup", "--from", bak}, {"restore", "--from", bak}, {"restore", "--from", bak, "--out", out, "extra"}} {
		if err := RunWorkspaceCLI(args); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
	if err := RunWorkspaceCLI([]string{"backup", "--out", bak}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + ".sqlite"); !os.IsNotExist(err) {
		t.Fatal("backup migrated the source")
	}
	if err := RunWorkspaceCLI([]string{"migrate"}); err != nil {
		t.Fatal(err)
	}
	args := []string{"restore", "--from", bak, "--out", out}
	if err := RunWorkspaceCLI(args); err != nil {
		t.Fatal(err)
	}
	if err := RunWorkspaceCLI(args); err == nil {
		t.Fatal("overwrote restored workspace")
	}
	got, err := config.LoadLegacy(filepath.Join(out, "preferences.json"))
	if err != nil || got.WorkspaceName != "offline" || got.WorkspaceRevision != 0 {
		t.Fatalf("failed to restore legacy profile: %v", err)
	}
	if _, err := os.Stat(path + ".sqlite"); err != nil {
		t.Fatal("restore changed the migrated source")
	}
}

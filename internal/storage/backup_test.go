package storage

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"mycode/internal/config"
)

func backupRead(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func backupWrite(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func assertMissing(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("unexpected path %q: %v", path, err)
	}
}

func TestBackupRestoreOfflineLayouts(t *testing.T) {
	for _, layout := range []string{"json", "sqlite-v1", "sqlite-v2"} {
		t.Run(layout, func(t *testing.T) {
			path, p := profile(t)
			switch layout {
			case "json":
				if err := config.Save(path, p); err != nil {
					t.Fatal(err)
				}
			case "sqlite-v1", "sqlite-v2":
				if err := SaveSettings(path, p); err != nil {
					t.Fatal(err)
				}
				if layout == "sqlite-v1" {
					db, err := open(path)
					if err != nil {
						t.Fatal(err)
					}
					raw, _ := json.Marshal(p.Threads[0].Messages)
					if _, err = db.Exec("UPDATE sessions SET messages=? WHERE id='one'", raw); err != nil {
						t.Fatal(err)
					}
					if _, err = db.Exec("DROP TABLE session_messages; PRAGMA user_version=1"); err != nil {
						t.Fatal(err)
					}
					if err = db.Close(); err != nil {
						t.Fatal(err)
					}
				}
				// SQLite remains authoritative even if its JSON mirrors were removed.
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				if err := os.RemoveAll(config.ThreadsDir(path)); err != nil {
					t.Fatal(err)
				}
			}
			main := path
			if layout != "json" {
				main = databasePath(path)
			}
			before := backupRead(t, main)
			checkpoint := ".workflows.json.d/" + strings.Repeat("a", 64) + ".json"
			extras := []string{".workflows.json", checkpoint, ".workflow-draft.json", ".workflow-templates.json"}
			for _, suffix := range extras {
				backupWrite(t, path+suffix, []byte(suffix))
			}
			omit := []string{"remote-devices.json", "cli-devices.json", "cache/other", "threads/temp.tmp", "preferences.json.sqlite-shm", checkpointDir + "/bad.json"}
			for _, file := range omit {
				backupWrite(t, filepath.Join(filepath.Dir(path), file), []byte("private"))
			}
			root := t.TempDir()
			bak, out := filepath.Join(root, "backup"), filepath.Join(root, "out")
			if err := Backup(path, bak); err != nil {
				t.Fatal(err)
			}
			if err := Restore(bak, out); err != nil {
				t.Fatal(err)
			}
			for _, copyDir := range []string{filepath.Join(bak, "workspace"), out} {
				if !bytes.Equal(before, backupRead(t, filepath.Join(copyDir, filepath.Base(main)))) {
					t.Fatal("profile bytes changed")
				}
				for _, file := range append(omit, profileName+".lock") {
					assertMissing(t, filepath.Join(copyDir, file))
				}
				for _, suffix := range extras {
					name := filepath.Join(copyDir, profileName+suffix)
					if string(backupRead(t, name)) != suffix {
						t.Fatalf("missing workflow data for %s", suffix)
					}
					if info, err := os.Stat(name); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
						t.Fatal("expected private permissions")
					}
				}
			}
			restored, err := Load(filepath.Join(out, profileName))
			if err != nil || !reflect.DeepEqual(p.Threads, restored.Threads) {
				t.Fatalf("restore failed: %v, %+v", err, restored.Threads)
			}
			if layout == "json" {
				assertMissing(t, databasePath(path))
			}
			if !bytes.Equal(before, backupRead(t, main)) {
				t.Fatal("backup changed the original database")
			}
		})
	}
}

func TestBackupCopiesRecoveryLogsWithoutOpeningSQLite(t *testing.T) {
	for _, suffix := range []string{"-wal", "-journal"} {
		t.Run(suffix, func(t *testing.T) {
			path, _ := profile(t)
			backupWrite(t, databasePath(path), []byte("opaque database bytes"))
			backupWrite(t, databasePath(path)+suffix, []byte("pending write"))
			root := t.TempDir()
			bak, out := filepath.Join(root, "backup"), filepath.Join(root, "restored")
			if err := Backup(path, bak); err != nil {
				t.Fatal(err)
			}
			if err := Restore(bak, out); err != nil {
				t.Fatal(err)
			}
			if string(backupRead(t, filepath.Join(out, profileName+".sqlite"+suffix))) != "pending write" {
				t.Fatal("missing recovery log")
			}
		})
	}
}

func TestBackupLockAndNewDirectoryRequired(t *testing.T) {
	path, p := profile(t)
	if err := config.Save(path, p); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	bak := filepath.Join(root, "backup")
	owner, err := Claim(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := Backup(path, bak); err == nil {
		t.Error("backed up an active profile")
	}
	if err := owner.Close(); err != nil {
		t.Fatal(err)
	}
	assertMissing(t, bak)
	if err := Backup(path, bak); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"", bak, root, path, filepath.Join(root, "absent", "nested")} {
		if err := Backup(path, dir); err == nil {
			t.Errorf("accepted backup output %q", dir)
		}
		if err := Restore(bak, dir); err == nil {
			t.Errorf("accepted restore output %q", dir)
		}
	}
	if Backup(path, filepath.Join(filepath.Dir(path), "inside")) == nil || Restore(bak, filepath.Join(bak, "inside")) == nil {
		t.Error("accepted output under source")
	}
	if err := Restore(bak, filepath.Join(root, "ok")); err != nil {
		t.Fatalf("existing backup damaged: %v", err)
	}
	empty, _ := profile(t)
	if Backup(empty, filepath.Join(root, "empty")) == nil {
		t.Fatal("accepted empty workspace")
	}
}

func TestRestoreRejectsChangedPayloadAndUnsafePaths(t *testing.T) {
	path, p := profile(t)
	if err := config.Save(path, p); err != nil {
		t.Fatal(err)
	}
	for _, change := range []string{"content", "missing", "extra", "root-extra", "traversal", "absolute", "backslash", "version", "duplicate", "invalid-manifest", "symlink", "symlink-dir", "symlink-manifest"} {
		t.Run(change, func(t *testing.T) {
			root := t.TempDir()
			bak, out := filepath.Join(root, "backup"), filepath.Join(root, "out")
			if err := Backup(path, bak); err != nil {
				t.Fatal(err)
			}
			meta := filepath.Join(bak, "manifest.json")
			payload := filepath.Join(bak, "workspace")
			file := config.ThreadFilePath(filepath.Join(payload, profileName), "one")
			switch change {
			case "content":
				backupWrite(t, file, []byte("changed"))
			case "missing":
				if err := os.Remove(file); err != nil {
					t.Fatal(err)
				}
			case "extra":
				backupWrite(t, filepath.Join(payload, "remote-devices.json"), []byte("private"))
			case "root-extra":
				backupWrite(t, filepath.Join(bak, "extra"), nil)
			case "invalid-manifest":
				backupWrite(t, meta, append(backupRead(t, meta), []byte("{}")...))
			case "symlink", "symlink-dir", "symlink-manifest":
				target := config.ThreadFilePath(path, "one")
				if change == "symlink-dir" {
					file = filepath.Dir(file)
					target = filepath.Dir(target)
				}
				if change == "symlink-manifest" {
					file = meta
					target = filepath.Join(root, "copy")
					backupWrite(t, target, backupRead(t, meta))
				}
				if err := os.RemoveAll(file); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, file); err != nil {
					t.Skip(err)
				}
			default:
				var m backupManifest
				if err := json.Unmarshal(backupRead(t, meta), &m); err != nil {
					t.Fatal(err)
				}
				switch change {
				case "traversal":
					m.Files[0].Path = "../escape"
				case "absolute":
					m.Files[0].Path = filepath.Join(root, "escape")
				case "backslash":
					m.Files[0].Path = `..\escape`
				case "version":
					m.Version++
				case "duplicate":
					m.Files[1] = m.Files[0]
				}
				raw, _ := json.Marshal(m)
				backupWrite(t, meta, raw)
			}
			if err := Restore(bak, out); err == nil {
				t.Fatal("accepted altered backup")
			}
			assertMissing(t, out)
			assertMissing(t, filepath.Join(root, "escape"))
			if _, err := os.Lstat(meta); err != nil {
				t.Fatal("removed input backup")
			}
		})
	}
}

func TestBackupRejectsLinks(t *testing.T) {
	for _, item := range []string{profileName, profileName + ".lock", "threads", "threads/one.json", checkpointDir} {
		t.Run(item, func(t *testing.T) {
			path, _ := profile(t)
			root := t.TempDir()
			backupWrite(t, path, []byte("{}"))
			name := filepath.Join(filepath.Dir(path), item)
			if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
				t.Fatal(err)
			}
			if item == profileName {
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			}
			target := filepath.Join(root, "private")
			backupWrite(t, target, []byte("sensitive"))
			if err := os.Symlink(target, name); err != nil {
				t.Skip(err)
			}
			out := filepath.Join(root, "backup")
			if err := Backup(path, out); err == nil {
				t.Fatal("accepted symbolic link")
			}
			assertMissing(t, out)
			if string(backupRead(t, target)) != "sensitive" {
				t.Fatal("modified target")
			}
		})
	}
}

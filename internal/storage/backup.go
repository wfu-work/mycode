package storage

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const (
	backupVersion = 1
	profileName   = "preferences.json"
	checkpointDir = profileName + ".workflows.json.d"
)

type backupEntry struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

type backupManifest struct {
	Version int           `json:"version"`
	Files   []backupEntry `json:"files"`
}

// Backup copies the offline profile byte-for-byte, including any SQLite
// recovery log. Opening a database here could migrate it before the backup.
func Backup(path, out string) error {
	if filepath.Base(path) != profileName {
		return errors.New("expected a preferences.json workspace path")
	}
	src, err := openBackupDir(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer src.Close()
	if info, err := src.Lstat(profileName + ".lock"); err == nil {
		if !info.Mode().IsRegular() {
			return errors.New("invalid workspace lock file")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	owner, err := Claim(path)
	if err != nil {
		return err
	}
	defer owner.Close()
	files, err := workspaceFiles(src, false)
	if err != nil {
		return err
	}
	return newBackupOutput(src.Name(), out, func(dst *os.Root) error {
		if err := dst.Mkdir("workspace", 0700); err != nil {
			return err
		}
		payload, err := dst.OpenRoot("workspace")
		if err != nil {
			return err
		}
		defer payload.Close()
		for i, name := range files {
			digest, err := copyWorkspaceFile(src, payload, name.Path)
			if err != nil {
				return err
			}
			files[i].SHA256 = digest
		}
		data, err := json.MarshalIndent(backupManifest{Version: backupVersion, Files: files}, "", "  ")
		if err != nil {
			return err
		}
		return dst.WriteFile("manifest.json", append(data, '\n'), 0600)
	})
}

// Restore only writes names independently discovered in the payload. No
// manifest string is ever used to construct a filesystem path.
func Restore(from, out string) error {
	src, err := openBackupDir(from)
	if err != nil {
		return err
	}
	defer src.Close()
	entries, err := fs.ReadDir(src.FS(), ".")
	if err != nil {
		return err
	}
	if len(entries) != 2 || entries[0].Name() != "manifest.json" || entries[1].Name() != "workspace" || !entries[1].IsDir() {
		return errors.New("expected only manifest.json and workspace/ in backup")
	}
	payload, err := src.OpenRoot("workspace")
	if err != nil {
		return err
	}
	defer payload.Close()
	files, err := workspaceFiles(payload, true)
	if err != nil {
		return err
	}
	meta, err := openBackupFile(src, "manifest.json")
	if err != nil {
		return err
	}
	defer meta.Close()
	var manifest backupManifest
	dec := json.NewDecoder(meta)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&manifest); err != nil {
		return fmt.Errorf("invalid workspace manifest: %w", err)
	}
	if dec.Decode(new(any)) != io.EOF || manifest.Version != backupVersion || len(manifest.Files) != len(files) {
		return errors.New("invalid workspace manifest version or file list")
	}
	return newBackupOutput(src.Name(), out, func(dst *os.Root) error {
		for i, file := range files {
			expected := manifest.Files[i]
			if file.Path != expected.Path {
				return fmt.Errorf("workspace manifest mismatch at %q", file.Path)
			}
			digest, err := copyWorkspaceFile(payload, dst, file.Path)
			if err != nil {
				return err
			}
			if digest != expected.SHA256 {
				return fmt.Errorf("workspace SHA-256 mismatch for %q", file.Path)
			}
		}
		return nil
	})
}

func openBackupDir(name string) (*os.Root, error) {
	if strings.TrimSpace(name) == "" {
		return nil, errors.New("directory is required")
	}
	name = filepath.Clean(name)
	info, err := os.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("not a regular directory: %q", name)
	}
	return os.OpenRoot(name)
}

// Reserve the output using a single exclusive mkdir. A failed operation can
// only clean up its own directory, never an existing profile or backup.
func newBackupOutput(src, out string, write func(*os.Root) error) error {
	if strings.TrimSpace(out) == "" {
		return errors.New("a new output directory is required")
	}
	out = filepath.Clean(out)
	parent, err := openBackupDir(filepath.Dir(out))
	if err != nil {
		return err
	}
	defer parent.Close()
	src, err = filepath.Abs(src)
	if err != nil {
		return err
	}
	src, err = filepath.EvalSymlinks(src)
	if err != nil {
		return err
	}
	dest, err := filepath.Abs(parent.Name())
	if err != nil {
		return err
	}
	dest, err = filepath.EvalSymlinks(dest)
	if err != nil {
		return err
	}
	if rel, err := filepath.Rel(src, dest); err == nil && filepath.IsLocal(rel) {
		return errors.New("output directory must be outside the source")
	}
	name := filepath.Base(out)
	if err := parent.Mkdir(name, 0700); err != nil {
		return err
	}
	dst, err := parent.OpenRoot(name)
	if err == nil {
		err = write(dst)
		err = errors.Join(err, dst.Close())
	}
	if err != nil {
		return errors.Join(err, parent.RemoveAll(name))
	}
	return nil
}

// The live data directory may contain paired devices, credentials and
// unrelated state. Omit all of it. A backup payload must match exactly.
func workspaceFiles(root *os.Root, strict bool) ([]backupEntry, error) {
	var files []backupEntry
	var profile, db, log bool
	err := fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || name == "." {
			return err
		}
		switch name {
		case "threads", checkpointDir:
			if !entry.IsDir() {
				return fmt.Errorf("invalid workspace directory %q", name)
			}
			return nil
		case profileName:
			profile = true
		case profileName + ".sqlite":
			db = true
		case profileName + ".sqlite-wal", profileName + ".sqlite-journal":
			log = true
		case profileName + ".workflows.json", profileName + ".workflow-draft.json", profileName + ".workflow-templates.json":
		default:
			if !workspaceChild(name) {
				if strict {
					return fmt.Errorf("unexpected workspace entry %q", name)
				}
				if entry.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("invalid workspace file %q", name)
		}
		files = append(files, backupEntry{Path: name})
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !profile && !db || log && !db {
		return nil, errors.New("missing workspace profile or SQLite database")
	}
	// The manifest has a canonical order independent of filesystem enumeration.
	slices.SortFunc(files, func(a, b backupEntry) int { return strings.Compare(a.Path, b.Path) })
	return files, nil
}

func workspaceChild(name string) bool {
	dir, base, ok := strings.Cut(name, "/")
	if !ok || !fs.ValidPath(name) {
		return false
	}
	id, ok := strings.CutSuffix(base, ".json")
	if !ok {
		return false
	}
	switch dir {
	case "threads":
		return validID(profileName, id) && !strings.ContainsAny(id, `:<>"|?*`)
	case checkpointDir:
		if len(id) != sha256.Size*2 || strings.ToLower(id) != id {
			return false
		}
		_, err := hex.DecodeString(id)
		return err == nil
	}
	return false
}

func openBackupFile(src *os.Root, name string) (*os.File, error) {
	info, err := src.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("invalid backup file %q", name)
	}
	f, err := src.Open(name)
	if err != nil {
		return nil, err
	}
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		f.Close()
		return nil, fmt.Errorf("backup file changed while opening %q", name)
	}
	return f, nil
}

func copyWorkspaceFile(src, dst *os.Root, name string) (string, error) {
	local, err := filepath.Localize(name)
	if err != nil {
		return "", err
	}
	in, err := openBackupFile(src, local)
	if err != nil {
		return "", err
	}
	defer in.Close()
	if dir := filepath.Dir(local); dir != "." {
		if err := dst.MkdirAll(dir, 0700); err != nil {
			return "", err
		}
	}
	out, err := dst.OpenFile(local, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	_, err = io.Copy(io.MultiWriter(out, hash), in)
	if err == nil {
		err = out.Sync()
	}
	if err = errors.Join(err, out.Close()); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

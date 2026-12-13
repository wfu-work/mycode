package updater

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// StagedUpdate holds a verified, extracted update ready to swap into place and
// relaunch the application.
type StagedUpdate struct {
	Version    string
	StageDir   string // Temporary directory to clean up after swap
	NewPath    string // Extracted MyCode.app bundle or standalone binary
	TargetPath string // Existing MyCode.app bundle or executable to replace
	IsBundle   bool   // True when replacing a macOS .app bundle
}

// DetectAppBundle checks whether execPath resides inside a macOS .app bundle
// (e.g. /Applications/MyCode.app/Contents/MacOS/MyCode) and returns the bundle root.
func DetectAppBundle(execPath string) (string, bool) {
	cleaned := filepath.Clean(execPath)
	parts := strings.Split(cleaned, string(filepath.Separator))
	for i := len(parts) - 1; i >= 2; i-- {
		if parts[i-1] == "MacOS" && parts[i-2] == "Contents" && i >= 3 && strings.HasSuffix(parts[i-3], ".app") {
			bundle := strings.Join(parts[:i-2], string(filepath.Separator))
			if strings.HasPrefix(cleaned, string(filepath.Separator)) && !strings.HasPrefix(bundle, string(filepath.Separator)) {
				bundle = string(filepath.Separator) + bundle
			}
			return bundle, true
		}
	}
	return "", false
}

// StageUpdate unpacks archivePath into a sibling staging directory and locates
// the replacement bundle or binary matching the currently running executable.
func StageUpdate(archivePath, version, execPath string) (*StagedUpdate, error) {
	if strings.TrimSpace(execPath) == "" {
		var err error
		execPath, err = os.Executable()
		if err != nil {
			return nil, fmt.Errorf("locate current executable: %w", err)
		}
	}
	if resolved, err := filepath.EvalSymlinks(execPath); err == nil {
		execPath = resolved
	}

	stageDir, err := os.MkdirTemp(filepath.Dir(archivePath), "mycode-stage-*")
	if err != nil {
		return nil, fmt.Errorf("create stage dir: %w", err)
	}

	cleanupOnErr := func(err error) (*StagedUpdate, error) {
		_ = os.RemoveAll(stageDir)
		return nil, err
	}

	lower := strings.ToLower(archivePath)
	switch {
	case strings.HasSuffix(lower, ".zip"):
		if runtime.GOOS == "darwin" {
			// Use ditto on macOS so symlinks, code signatures, xattrs, and
			// stapled notarization tickets stay intact.
			if err := extractZipDitto(archivePath, stageDir); err != nil {
				if err2 := extractZipPureGo(archivePath, stageDir); err2 != nil {
					return cleanupOnErr(fmt.Errorf("extract zip: %w", err))
				}
			}
		} else {
			if err := extractZipPureGo(archivePath, stageDir); err != nil {
				return cleanupOnErr(fmt.Errorf("extract zip: %w", err))
			}
		}
	case strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz"):
		if err := extractTarGz(archivePath, stageDir); err != nil {
			return cleanupOnErr(fmt.Errorf("extract tar.gz: %w", err))
		}
	default:
		return cleanupOnErr(fmt.Errorf("unsupported archive format: %s", filepath.Base(archivePath)))
	}

	if bundleTarget, ok := DetectAppBundle(execPath); ok {
		newBundle, err := findAppBundle(stageDir)
		if err != nil {
			return cleanupOnErr(err)
		}
		exeInside := filepath.Join(newBundle, "Contents", "MacOS", "MyCode")
		if info, err := os.Stat(exeInside); err != nil || info.IsDir() {
			return cleanupOnErr(errors.New("staged MyCode.app is missing Contents/MacOS/MyCode"))
		}
		return &StagedUpdate{
			Version:    version,
			StageDir:   stageDir,
			NewPath:    newBundle,
			TargetPath: bundleTarget,
			IsBundle:   true,
		}, nil
	}

	newBin, err := findStandaloneBinary(stageDir)
	if err != nil {
		return cleanupOnErr(err)
	}
	return &StagedUpdate{
		Version:    version,
		StageDir:   stageDir,
		NewPath:    newBin,
		TargetPath: execPath,
		IsBundle:   false,
	}, nil
}

// ApplyAndRelaunch installs staged over the current application and starts the
// new version. On success, the caller should close resources and exit cleanly.
func ApplyAndRelaunch(staged *StagedUpdate) error {
	if staged == nil || staged.NewPath == "" || staged.TargetPath == "" {
		return errors.New("staged update is incomplete")
	}

	// Verify parent directory is writable before initiating replacement.
	targetDir := filepath.Dir(staged.TargetPath)
	probe, err := os.CreateTemp(targetDir, ".mycode-update-probe-*")
	if err != nil {
		return fmt.Errorf("installation directory %s is not writable: %w", targetDir, err)
	}
	probeName := probe.Name()
	_ = probe.Close()
	_ = os.Remove(probeName)

	if staged.IsBundle && runtime.GOOS == "darwin" {
		return spawnMacOSBundleSwap(staged, os.Getpid())
	}
	return applyStandaloneBinary(staged)
}

func spawnMacOSBundleSwap(staged *StagedUpdate, oldPID int) error {
	// Detached POSIX shell helper waits for the current MyCode process to exit,
	// atomically swaps MyCode.app (with rollback on error), cleans staging files,
	// and relaunches the updated app bundle via `open -n`.
	script := `
OLD_PID="$1"
NEW_APP="$2"
TARGET_APP="$3"
STAGE_DIR="$4"
BACKUP="${TARGET_APP}.prev.$$"

i=0
while kill -0 "$OLD_PID" 2>/dev/null; do
  sleep 0.1
  i=$((i + 1))
  if [ "$i" -ge 120 ]; then
    break
  fi
done

if [ -e "$TARGET_APP" ]; then
  mv "$TARGET_APP" "$BACKUP" || exit 1
fi

if ! mv "$NEW_APP" "$TARGET_APP" 2>/dev/null; then
  if ! ditto "$NEW_APP" "$TARGET_APP"; then
    [ -e "$BACKUP" ] && mv "$BACKUP" "$TARGET_APP"
    exit 1
  fi
fi

rm -rf "$BACKUP" "$STAGE_DIR"
open -n "$TARGET_APP" >/dev/null 2>&1 &
`
	cmd := exec.Command("/bin/sh", "-c", script, "mycode-updater",
		strconv.Itoa(oldPID), staged.NewPath, staged.TargetPath, staged.StageDir)
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("launch updater helper: %w", err)
	}
	return nil
}

func applyStandaloneBinary(staged *StagedUpdate) error {
	if err := os.Chmod(staged.NewPath, 0o755); err != nil && runtime.GOOS != "windows" {
		return err
	}

	targetDir := filepath.Dir(staged.TargetPath)
	tmpTarget := filepath.Join(targetDir, "."+filepath.Base(staged.TargetPath)+".new")
	if err := copyFile(staged.NewPath, tmpTarget, 0o755); err != nil {
		return fmt.Errorf("stage replacement binary: %w", err)
	}

	if runtime.GOOS == "windows" {
		backup := staged.TargetPath + ".old"
		_ = os.Remove(backup)
		if err := os.Rename(staged.TargetPath, backup); err != nil {
			_ = os.Remove(tmpTarget)
			return fmt.Errorf("backup running binary: %w", err)
		}
		if err := os.Rename(tmpTarget, staged.TargetPath); err != nil {
			_ = os.Rename(backup, staged.TargetPath)
			_ = os.Remove(tmpTarget)
			return fmt.Errorf("install replacement binary: %w", err)
		}
	} else {
		if err := os.Rename(tmpTarget, staged.TargetPath); err != nil {
			_ = os.Remove(tmpTarget)
			return fmt.Errorf("replace binary: %w", err)
		}
	}

	_ = os.RemoveAll(staged.StageDir)
	cmd := exec.Command(staged.TargetPath, os.Args[1:]...)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("relaunch updated binary: %w", err)
	}
	return nil
}

func extractZipDitto(archivePath, destDir string) error {
	cmd := exec.Command("/usr/bin/ditto", "-x", "-k", archivePath, destDir)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("ditto: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func extractZipPureGo(archivePath, destDir string) error {
	r, err := zip.OpenReader(archivePath)
	if err != nil {
		return err
	}
	defer r.Close()

	cleanDest := filepath.Clean(destDir)
	for _, f := range r.File {
		target, err := safeJoin(cleanDest, f.Name)
		if err != nil {
			return err
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		mode := f.Mode()
		if mode == 0 {
			mode = 0o644
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		err = writeFileFromReader(target, rc, mode)
		_ = rc.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func extractTarGz(archivePath, destDir string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	cleanDest := filepath.Clean(destDir)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		target, err := safeJoin(cleanDest, hdr.Name)
		if err != nil {
			return err
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			mode := os.FileMode(hdr.Mode)
			if mode == 0 {
				mode = 0o644
			}
			if err := writeFileFromReader(target, tr, mode); err != nil {
				return err
			}
		}
	}
	return nil
}

func safeJoin(base, rel string) (string, error) {
	target := filepath.Clean(filepath.Join(base, rel))
	if target != base && !strings.HasPrefix(target, base+string(filepath.Separator)) {
		return "", fmt.Errorf("archive entry escapes target directory: %q", rel)
	}
	return target, nil
}

func writeFileFromReader(path string, r io.Reader, mode os.FileMode) error {
	out, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, r)
	return err
}

func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	return writeFileFromReader(dst, in, mode)
}

func findAppBundle(dir string) (string, error) {
	var found string
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && strings.HasSuffix(d.Name(), ".app") {
			found = path
			return filepath.SkipAll
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if found == "" {
		return "", errors.New("no .app bundle found inside release archive")
	}
	return found, nil
}

func findStandaloneBinary(dir string) (string, error) {
	candidates := []string{"MyCode.exe", "mycode", "MyCode"}
	// First check inside a macOS .app bundle if a non-bundle dev binary downloaded the macOS zip.
	if bundle, err := findAppBundle(dir); err == nil {
		exe := filepath.Join(bundle, "Contents", "MacOS", "MyCode")
		if info, err := os.Stat(exe); err == nil && !info.IsDir() {
			return exe, nil
		}
	}
	var found string
	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		for _, c := range candidates {
			if d.Name() == c {
				found = path
				return filepath.SkipAll
			}
		}
		return nil
	})
	if found == "" {
		return "", errors.New("no MyCode executable found inside release archive")
	}
	return found, nil
}

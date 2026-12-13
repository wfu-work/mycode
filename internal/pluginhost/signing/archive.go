package signing

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"mycode/internal/contract/plugin"
)

const (
	// MaxArchiveBytes caps both compressed and total decompressed archive sizes (64 MiB).
	MaxArchiveBytes int64 = 64 << 20
	// MaxArchiveFiles caps the maximum number of entries in a .mcpkg archive.
	MaxArchiveFiles = 2048
	// ManifestFileName is the required root manifest file inside every .mcpkg archive.
	ManifestFileName = "manifest.json"
)

var (
	ErrPathTraversal   = errors.New("signing: archive path traversal detected")
	ErrSymlinkEscape   = errors.New("signing: archive symlink escapes extraction root")
	ErrArchiveTooLarge = errors.New("signing: archive exceeds 64MiB safety limit")
	ErrTooManyFiles    = errors.New("signing: archive exceeds maximum file count")
	ErrMissingManifest = errors.New("signing: archive missing manifest.json")
	ErrMissingEntry    = errors.New("signing: archive missing declared entrypoint")
	ErrUnsupportedNode = errors.New("signing: archive contains unsupported entry type")
)

// PackageFile represents one regular file to embed inside a .mcpkg archive.
type PackageFile struct {
	Name string
	Data []byte
	Mode int64 // default 0o644 if zero
}

// ArchiveMetadata summarizes a verified and extracted .mcpkg package.
type ArchiveMetadata struct {
	Manifest         plugin.Manifest
	ArchiveSHA256    string
	EntrypointSHA256 string
	EntrypointPath   string
	FilesSHA256      map[string]string
	ExtractDir       string
	TotalBytes       int64
	FileCount        int
}

// BuildArchive creates a deterministic tar.gz (.mcpkg) containing manifest.json and files.
// It returns the hex SHA-256 digest of the generated compressed archive.
func BuildArchive(w io.Writer, manifest plugin.Manifest, files []PackageFile) (string, error) {
	if err := ValidateManifest(manifest); err != nil {
		return "", err
	}
	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return "", fmt.Errorf("signing: marshal manifest.json: %w", err)
	}
	manifestBytes = append(manifestBytes, '\n')

	sortedFiles := make([]PackageFile, len(files))
	copy(sortedFiles, files)
	sort.Slice(sortedFiles, func(i, j int) bool {
		return sortedFiles[i].Name < sortedFiles[j].Name
	})

	seen := map[string]bool{ManifestFileName: true}
	var totalBytes int64 = int64(len(manifestBytes))
	for i := range sortedFiles {
		clean := path.Clean(sortedFiles[i].Name)
		if err := validateSafeRelPath(sortedFiles[i].Name); err != nil {
			return "", fmt.Errorf("%w: %s (%v)", ErrPathTraversal, sortedFiles[i].Name, err)
		}
		if seen[clean] {
			return "", fmt.Errorf("signing: duplicate archive entry %q", clean)
		}
		seen[clean] = true
		sortedFiles[i].Name = clean
		totalBytes += int64(len(sortedFiles[i].Data))
		if totalBytes > MaxArchiveBytes {
			return "", ErrArchiveTooLarge
		}
	}

	hasher := sha256.New()
	mw := io.MultiWriter(w, hasher)
	gzw := gzip.NewWriter(mw)
	gzw.ModTime = time.Unix(0, 0).UTC()
	tw := tar.NewWriter(gzw)

	writeFile := func(name string, data []byte, mode int64) error {
		if mode == 0 {
			mode = 0o644
		}
		hdr := &tar.Header{
			Name:     name,
			Mode:     mode & 0o755,
			Size:     int64(len(data)),
			ModTime:  time.Unix(0, 0).UTC(),
			Typeflag: tar.TypeReg,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		_, err := tw.Write(data)
		return err
	}

	if err := writeFile(ManifestFileName, manifestBytes, 0o644); err != nil {
		_ = tw.Close()
		_ = gzw.Close()
		return "", fmt.Errorf("signing: write manifest.json: %w", err)
	}
	for _, f := range sortedFiles {
		if err := writeFile(f.Name, f.Data, f.Mode); err != nil {
			_ = tw.Close()
			_ = gzw.Close()
			return "", fmt.Errorf("signing: write %s: %w", f.Name, err)
		}
	}
	if err := tw.Close(); err != nil {
		_ = gzw.Close()
		return "", fmt.Errorf("signing: close tar: %w", err)
	}
	if err := gzw.Close(); err != nil {
		return "", fmt.Errorf("signing: close gzip: %w", err)
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

// BuildArchiveBytes builds a .mcpkg archive into memory and returns (bytes, sha256Hex, err).
func BuildArchiveBytes(manifest plugin.Manifest, files []PackageFile) ([]byte, string, error) {
	var buf bytes.Buffer
	digest, err := BuildArchive(&buf, manifest, files)
	if err != nil {
		return nil, "", err
	}
	return buf.Bytes(), digest, nil
}

// ExtractArchive safely extracts a .mcpkg (tar.gz) archive into destDir.
// It rejects path traversal (..), symlinks/hardlinks, size bombs (>64MiB),
// and computes both the archive SHA-256 and declared entrypoint SHA-256.
func ExtractArchive(r io.Reader, destDir string) (*ArchiveMetadata, error) {
	if destDir == "" {
		return nil, errors.New("signing: destDir is required")
	}
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return nil, fmt.Errorf("signing: create dest dir: %w", err)
	}
	absDest, err := filepath.Abs(destDir)
	if err != nil {
		return nil, fmt.Errorf("signing: resolve dest dir: %w", err)
	}
	if evalDest, err := filepath.EvalSymlinks(absDest); err == nil {
		absDest = evalDest
	}

	archiveHasher := sha256.New()
	compLimit := &limitCounterReader{
		r:     io.TeeReader(r, archiveHasher),
		limit: MaxArchiveBytes,
	}

	gzr, err := gzip.NewReader(compLimit)
	if err != nil {
		if errors.Is(err, ErrArchiveTooLarge) || compLimit.exceeded {
			return nil, ErrArchiveTooLarge
		}
		return nil, fmt.Errorf("signing: open gzip stream: %w", err)
	}
	defer gzr.Close()

	decompLimit := &limitCounterReader{
		r:     gzr,
		limit: MaxArchiveBytes,
	}
	tr := tar.NewReader(decompLimit)

	meta := &ArchiveMetadata{
		ExtractDir:  absDest,
		FilesSHA256: make(map[string]string),
	}
	seenFiles := make(map[string]bool)
	var totalExtracted int64
	hasManifest := false

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if errors.Is(err, ErrArchiveTooLarge) || decompLimit.exceeded || compLimit.exceeded {
				return nil, ErrArchiveTooLarge
			}
			return nil, fmt.Errorf("signing: read tar header: %w", err)
		}

		meta.FileCount++
		if meta.FileCount > MaxArchiveFiles {
			return nil, ErrTooManyFiles
		}

		entryName := strings.TrimPrefix(hdr.Name, "./")
		if entryName == "" || entryName == "." {
			continue
		}
		if hdr.Typeflag == tar.TypeDir {
			entryName = strings.TrimSuffix(entryName, "/")
			if entryName == "" || entryName == "." {
				continue
			}
		}
		if err := validateSafeRelPath(entryName); err != nil {
			return nil, fmt.Errorf("%w: %s (%v)", ErrPathTraversal, hdr.Name, err)
		}

		targetPath := filepath.Join(absDest, filepath.FromSlash(entryName))
		if !isWithinRoot(absDest, targetPath) {
			return nil, fmt.Errorf("%w: %s", ErrPathTraversal, hdr.Name)
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := ensureNoSymlinkAncestors(absDest, targetPath); err != nil {
				return nil, err
			}
			if err := os.MkdirAll(targetPath, 0o755); err != nil {
				return nil, fmt.Errorf("signing: mkdir %s: %w", entryName, err)
			}

		case tar.TypeReg, tar.TypeRegA:
			if hdr.Size < 0 || hdr.Size > MaxArchiveBytes || totalExtracted+hdr.Size > MaxArchiveBytes {
				return nil, ErrArchiveTooLarge
			}
			parentDir := filepath.Dir(targetPath)
			if err := ensureNoSymlinkAncestors(absDest, parentDir); err != nil {
				return nil, err
			}
			if err := os.MkdirAll(parentDir, 0o755); err != nil {
				return nil, fmt.Errorf("signing: mkdir parent for %s: %w", entryName, err)
			}
			if st, err := os.Lstat(targetPath); err == nil && st.Mode()&os.ModeSymlink != 0 {
				return nil, fmt.Errorf("%w: target %s is a symlink", ErrSymlinkEscape, entryName)
			}

			cleanEntry := path.Clean(entryName)
			if seenFiles[cleanEntry] {
				return nil, fmt.Errorf("signing: duplicate archive entry %q", cleanEntry)
			}
			seenFiles[cleanEntry] = true

			perm := os.FileMode(hdr.Mode) & 0o755
			if perm&0o600 == 0 {
				perm |= 0o644
			}
			outFile, err := os.OpenFile(targetPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
			if err != nil {
				return nil, fmt.Errorf("signing: create %s: %w", entryName, err)
			}
			fileHasher := sha256.New()
			written, copyErr := io.Copy(io.MultiWriter(outFile, fileHasher), tr)
			closeErr := outFile.Close()
			if copyErr != nil {
				if errors.Is(copyErr, ErrArchiveTooLarge) || decompLimit.exceeded || compLimit.exceeded {
					return nil, ErrArchiveTooLarge
				}
				return nil, fmt.Errorf("signing: extract %s: %w", entryName, copyErr)
			}
			if closeErr != nil {
				return nil, fmt.Errorf("signing: close %s: %w", entryName, closeErr)
			}
			totalExtracted += written
			if totalExtracted > MaxArchiveBytes {
				return nil, ErrArchiveTooLarge
			}
			if cleanEntry == ManifestFileName {
				hasManifest = true
			} else {
				meta.FilesSHA256[cleanEntry] = hex.EncodeToString(fileHasher.Sum(nil))
			}

		case tar.TypeSymlink, tar.TypeLink:
			return nil, fmt.Errorf("%w: links are forbidden (%s -> %s)", ErrSymlinkEscape, hdr.Name, hdr.Linkname)

		default:
			return nil, fmt.Errorf("%w: entry %s type %q", ErrUnsupportedNode, hdr.Name, hdr.Typeflag)
		}
	}

	// Drain any trailing gzip bytes so ArchiveSHA256 covers the full stream.
	if _, err := io.Copy(io.Discard, compLimit); err != nil {
		if errors.Is(err, ErrArchiveTooLarge) || compLimit.exceeded {
			return nil, ErrArchiveTooLarge
		}
		return nil, fmt.Errorf("signing: drain archive stream: %w", err)
	}

	meta.TotalBytes = totalExtracted
	meta.ArchiveSHA256 = hex.EncodeToString(archiveHasher.Sum(nil))

	if !hasManifest {
		return nil, ErrMissingManifest
	}
	manifestBytes, err := os.ReadFile(filepath.Join(absDest, ManifestFileName))
	if err != nil {
		return nil, fmt.Errorf("signing: read manifest.json: %w", err)
	}
	if err := json.Unmarshal(manifestBytes, &meta.Manifest); err != nil {
		return nil, fmt.Errorf("%w: decode manifest.json: %v", ErrInvalidManifest, err)
	}
	if err := ValidateManifest(meta.Manifest); err != nil {
		return nil, err
	}

	if ep := strings.TrimSpace(meta.Manifest.Entrypoint); ep != "" {
		epPath := filepath.Join(absDest, filepath.FromSlash(path.Clean(ep)))
		if !isWithinRoot(absDest, epPath) {
			return nil, fmt.Errorf("%w: entrypoint %s", ErrPathTraversal, ep)
		}
		st, err := os.Lstat(epPath)
		if err != nil || !st.Mode().IsRegular() {
			return nil, fmt.Errorf("%w: %s", ErrMissingEntry, ep)
		}
		epHash, err := hashFileSHA256(epPath)
		if err != nil {
			return nil, fmt.Errorf("signing: hash entrypoint: %w", err)
		}
		meta.EntrypointPath = epPath
		meta.EntrypointSHA256 = epHash
	}

	if meta.Manifest.Agent != nil && strings.TrimSpace(meta.Manifest.Agent.BrandSVGFile) != "" {
		svgRel := path.Clean(strings.TrimSpace(meta.Manifest.Agent.BrandSVGFile))
		svgPath := filepath.Join(absDest, filepath.FromSlash(svgRel))
		if !isWithinRoot(absDest, svgPath) {
			return nil, fmt.Errorf("%w: brand_svg_file %s", ErrPathTraversal, svgRel)
		}
		if st, err := os.Lstat(svgPath); err != nil || !st.Mode().IsRegular() {
			return nil, fmt.Errorf("%w: brand_svg_file %s", ErrMissingEntry, svgRel)
		}
	}

	return meta, nil
}

// InspectArchive validates a .mcpkg archive in a temporary directory and returns its metadata.
func InspectArchive(r io.Reader) (*ArchiveMetadata, error) {
	tmp, err := os.MkdirTemp("", "mycode-mcpkg-inspect-*")
	if err != nil {
		return nil, fmt.Errorf("signing: create inspect temp dir: %w", err)
	}
	defer os.RemoveAll(tmp)
	meta, err := ExtractArchive(r, tmp)
	if err != nil {
		return nil, err
	}
	meta.ExtractDir = ""
	meta.EntrypointPath = ""
	return meta, nil
}

type limitCounterReader struct {
	r        io.Reader
	limit    int64
	read     int64
	exceeded bool
}

func (l *limitCounterReader) Read(p []byte) (int, error) {
	n, err := l.r.Read(p)
	l.read += int64(n)
	if l.read > l.limit {
		l.exceeded = true
		return 0, ErrArchiveTooLarge
	}
	return n, err
}

func isWithinRoot(root, candidate string) bool {
	rel, err := filepath.Rel(root, candidate)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func ensureNoSymlinkAncestors(root, target string) error {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return ErrPathTraversal
	}
	if rel == "." {
		return nil
	}
	cur := root
	for _, seg := range strings.Split(rel, string(filepath.Separator)) {
		if seg == "" || seg == "." {
			continue
		}
		cur = filepath.Join(cur, seg)
		st, err := os.Lstat(cur)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if st.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: symlink ancestor %s", ErrSymlinkEscape, seg)
		}
	}
	return nil
}

func hashFileSHA256(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

package git

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
)

// WorktreeEntry is a lazy uncommitted diff. The HEAD object ID and status
// come from the same Git operation, including on a branch switch. Keep the
// original disk location private so callers can prefix Path for multi-repo UI.
type WorktreeEntry struct {
	Path, ChangeKind string
	dir, rel, blob   string
}

// WorktreeStatus lists tracked and untracked paths without loading their
// contents or invoking a separate process per file. -z keeps tabs, quotes,
// Unicode and literal arrows in filenames intact.
func WorktreeStatus(ctx context.Context, dir string) ([]WorktreeEntry, error) {
	dir = expandHome(dir)
	raw, err := runGit(ctx, dir, "--no-optional-locks", "status", "--porcelain=v2", "-z", "-uall")
	if err != nil {
		return nil, err
	}
	var tracked, untracked []WorktreeEntry
	for raw != "" {
		var record string
		record, raw, _ = strings.Cut(raw, "\x00")
		if record == "" {
			continue
		}
		entry := WorktreeEntry{dir: dir}
		switch record[0] {
		case '?':
			if len(record) < 3 {
				return nil, fmt.Errorf("invalid untracked Git status entry")
			}
			entry.rel = record[2:]
			entry.ChangeKind = "A"
		case '1', '2', 'u':
			// Porcelain v2 paths follow 8 fields for ordinary entries, 9 for a
			// rename/copy, and 10 for an unmerged path (with three index stages).
			fields := 8
			if record[0] == '2' {
				fields = 9
				_, raw, _ = strings.Cut(raw, "\x00")
			}
			if record[0] == 'u' {
				fields = 10
			}
			parts := strings.SplitN(record, " ", fields+1)
			if len(parts) != fields+1 {
				return nil, fmt.Errorf("invalid tracked Git status entry")
			}
			entry.rel = parts[fields]
			xy := parts[1]
			entry.ChangeKind = "M"
			switch {
			case strings.Contains(xy, "A"):
				entry.ChangeKind = "A"
			case strings.Contains(xy, "D"):
				entry.ChangeKind = "D"
			}
			if entry.ChangeKind != "A" && parts[3] != "160000" {
				entry.blob = parts[6]
				if record[0] == 'u' {
					entry.blob = parts[7] // ours
				}
				if strings.Trim(entry.blob, "0") == "" {
					entry.blob = ""
				}
			}
		default:
			continue
		}
		if !filepath.IsLocal(entry.rel) {
			return nil, fmt.Errorf("invalid Git path %q", entry.rel)
		}
		entry.Path = strings.Clone(entry.rel)
		if record[0] == '?' {
			untracked = append(untracked, entry)
		} else {
			tracked = append(tracked, entry)
		}
	}
	return append(tracked, untracked...), nil
}

// BlobID identifies immutable HEAD contents, or is empty for new files.
func (e WorktreeEntry) BlobID() string { return e.blob }

// WorktreeBlobs lazily opens one cat-file process for cache misses in a
// single request. Close it after the last read. Do not share it across requests.
type WorktreeBlobs struct {
	dir    string
	cmd    *exec.Cmd
	in     io.WriteCloser
	out    *bufio.Reader
	stderr bytes.Buffer
}

func (b *WorktreeBlobs) Close() {
	if b.cmd == nil {
		return
	}
	_ = b.in.Close()
	_ = b.cmd.Wait()
	b.cmd = nil
}

func (b *WorktreeBlobs) start(ctx context.Context, bin, dir string) error {
	cmd := backgroundCommand(ctx, bin, "cat-file", "--batch=%(objecttype) %(objectsize)")
	cmd.Dir = dir
	cmd.Env = gitCommandEnv()
	b.stderr.Reset()
	cmd.Stderr = &b.stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		_ = in.Close()
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	b.dir, b.cmd, b.in, b.out = dir, cmd, in, bufio.NewReader(out)
	return nil
}

func (b *WorktreeBlobs) ReadBase(ctx context.Context, e WorktreeEntry) (string, error) {
	if e.blob == "" {
		return "", nil
	}
	if b.dir != e.dir {
		b.Close()
	}
	return withGitBinary(func(bin string) (string, string, error) {
		if b.cmd == nil {
			if err := b.start(ctx, bin, e.dir); err != nil {
				return "", "", err
			}
		}
		var size int64
		var text string
		_, err := io.WriteString(b.in, e.blob+"\n")
		if err == nil {
			_, err = fmt.Fscanf(b.out, "blob %d\n", &size)
		}
		if err == nil {
			text, err = readDiffContent(b.out, size)
		}
		if err == nil && size <= maxDiffFileBytes {
			// cat-file terminates each binary payload with one separator.
			var sep byte
			sep, err = b.out.ReadByte()
			if err == nil && sep == '\n' {
				return text, "", nil
			}
			if err == nil {
				err = fmt.Errorf("invalid cat-file separator")
			}
		}
		// For truncated files readDiffContent stops at the preview limit. Stop
		// this process so an unread large blob cannot block the next request.
		_ = b.cmd.Process.Kill()
		b.Close()
		if ctx.Err() != nil {
			return "", "", ctx.Err()
		}
		return text, strings.TrimSpace(b.stderr.String()), err
	})
}

// ReadCurrent deliberately reads live data, even if size and mtime match a
// previous request. Reuse the binary, large-file and FIFO guards of diff.go.
func (e WorktreeEntry) ReadCurrent() string {
	if e.ChangeKind == "D" {
		return ""
	}
	text, _ := readDiffFile(filepath.Join(e.dir, e.rel))
	return text
}

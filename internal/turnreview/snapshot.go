// Package turnreview keeps bounded private overlays on top of immutable Git
// commits. It never stages, stashes or checks out files in the user's worktree.
package turnreview

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

const fileLimit = 2 << 20
const overlayLimit = 16 << 20

var ErrUnavailable = errors.New("snapshot unavailable")
var ErrStale = errors.New("review changed")

type File struct {
	Path string `json:"path"`
	Kind string `json:"kind"`
}
type change struct {
	File
	Mode   os.FileMode
	Digest string
	Data   []byte `json:",omitempty"`
}
type snapshot struct {
	Head, Branch, Repo, Index string
	Changes                   []change
	Skipped                   []File
}

func hash(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

func git(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"--no-optional-locks", "-c", "core.fsmonitor=false", "-c", "core.hooksPath=" + os.DevNull}, args...)...)
	cmd.Dir = dir
	for _, v := range os.Environ() {
		if !strings.HasPrefix(v, "GIT_") {
			cmd.Env = append(cmd.Env, v)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0", "GIT_NO_LAZY_FETCH=1")
	return cmd.Output()
}

func safePath(path string) bool {
	if !filepath.IsLocal(path) || path == "." || !utf8.ValidString(path) || strings.ContainsAny(path, "\\:\x00") || filepath.ToSlash(filepath.Clean(path)) != path {
		return false
	}
	for _, part := range strings.Split(path, "/") {
		if strings.EqualFold(part, ".git") {
			return false
		}
	}
	return true
}

func sensitive(path string) bool {
	for _, s := range strings.Split(strings.ToLower(path), "/") {
		switch s {
		case ".ssh", ".aws", ".gnupg", ".npmrc", ".netrc", ".pypirc", "id_rsa", "id_ed25519", "auth.json", ".git-credentials", "local.properties", "key.properties":
			return true
		}
		if strings.HasPrefix(s, ".env") || strings.Contains(s, "credential") || strings.Contains(s, "secret") || strings.Contains(s, "password") {
			return true
		}
		switch filepath.Ext(s) {
		case ".pem", ".key", ".p12", ".pfx", ".jks", ".keystore", ".kdbx":
			return true
		}
	}
	return false
}

func revision(ctx context.Context, dir string) (snapshot, error) {
	out, err := git(ctx, dir, "rev-parse", "--show-toplevel", "--path-format=absolute", "--git-common-dir", "--abbrev-ref", "HEAD")
	if err != nil {
		return snapshot{}, err
	}
	fields := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
	if len(fields) != 3 {
		return snapshot{}, ErrUnavailable
	}
	a, e1 := filepath.EvalSymlinks(dir)
	b, e2 := filepath.EvalSymlinks(fields[0])
	if e1 != nil || e2 != nil || a != b {
		return snapshot{}, ErrUnavailable
	}
	head, err := git(ctx, dir, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return snapshot{}, err
	}
	return snapshot{Head: strings.TrimSpace(string(head)), Branch: fields[2], Repo: fields[1]}, nil
}

// --no-renames represents both sides of a staged rename. A staged deletion
// followed by a recreated file at the same path is read once from disk.
func capture(ctx context.Context, dir string, includeIgnored bool) (snapshot, error) {
	state, err := revision(ctx, dir)
	if err != nil {
		return snapshot{}, err
	}
	args := []string{"status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=all"}
	if includeIgnored {
		args = append(args, "--ignored=matching")
	}
	raw, err := git(ctx, dir, args...)
	if err != nil {
		return snapshot{}, err
	}
	index, err := git(ctx, dir, "ls-files", "--stage", "-z")
	if err != nil {
		return snapshot{}, err
	}
	state.Index = hash(index)
	root, err := os.OpenRoot(dir)
	if err != nil {
		return snapshot{}, err
	}
	defer root.Close()
	names := map[string]string{}
	for _, record := range strings.Split(string(raw), "\x00") {
		if record == "" {
			continue
		}
		if len(record) < 4 {
			return snapshot{}, ErrUnavailable
		}
		name := record[3:]
		if record[:2] == "!!" {
			if len(state.Skipped) < 100 {
				state.Skipped = append(state.Skipped, File{name, "ignored"})
			}
			continue
		}
		if !safePath(name) {
			return snapshot{}, ErrUnavailable
		}
		kind := "M"
		if strings.ContainsAny(record[:2], "A?") {
			kind = "A"
		}
		names[name] = kind
	}
	if len(names) > 4096 {
		return snapshot{}, ErrUnavailable
	}
	keys := make([]string, 0, len(names))
	for name := range names {
		keys = append(keys, name)
	}
	sort.Strings(keys)
	remaining := overlayLimit
	for _, name := range keys {
		if err := ctx.Err(); err != nil {
			return snapshot{}, err
		}
		info, err := root.Lstat(name)
		item := change{File: File{name, names[name]}}
		if sensitive(name) {
			item.Kind = "sensitive"
		} else if errors.Is(err, os.ErrNotExist) {
			item.Kind = "D"
		} else if err != nil {
			return snapshot{}, err
		} else if !info.Mode().IsRegular() {
			item.Kind = "special"
		} else if info.Size() > fileLimit || info.Size() > int64(remaining) {
			item.Kind = "large"
		} else {
			f, err := root.Open(name)
			if err != nil {
				return snapshot{}, err
			}
			fi, err := f.Stat()
			if err != nil || !os.SameFile(info, fi) {
				f.Close()
				return snapshot{}, ErrStale
			}
			data, err := io.ReadAll(io.LimitReader(f, fileLimit+1))
			f.Close()
			if err != nil || len(data) != int(info.Size()) {
				return snapshot{}, ErrStale
			}
			if bytes.Contains(data, []byte("PRIVATE KEY-----")) {
				item.Kind = "sensitive"
			} else {
				remaining -= len(data)
				item.Data = data
				item.Digest = hash(data)
				item.Mode = info.Mode().Perm()
			}
		}
		if item.Digest == "" && item.Kind != "D" {
			state.Skipped = append(state.Skipped, item.File)
			continue
		}
		state.Changes = append(state.Changes, item)
	}
	return state, nil
}

func (s snapshot) version() string {
	s.Changes = slices.Clone(s.Changes)
	for i := range s.Changes {
		s.Changes[i].Data = nil
	}
	s.Skipped = slices.DeleteFunc(slices.Clone(s.Skipped), func(f File) bool { return f.Kind == "ignored" })
	data, _ := json.Marshal(s)
	return hash(data)
}

func (s snapshot) complete() bool {
	for _, f := range s.Skipped {
		if f.Kind != "ignored" {
			return false
		}
	}
	return true
}

func changed(ctx context.Context, dir string, before, after snapshot) []string {
	old := map[string]string{}
	for _, c := range before.Changes {
		old[c.Path] = fmt.Sprint(c.Digest, c.Mode, c.Kind)
	}
	for _, c := range after.Changes {
		if old[c.Path] == fmt.Sprint(c.Digest, c.Mode, c.Kind) {
			delete(old, c.Path)
		} else {
			old[c.Path] = ""
		}
	}
	if before.Head != after.Head {
		raw, err := git(ctx, dir, "diff", "--name-only", "--no-renames", "-z", before.Head, after.Head, "--")
		if err == nil {
			for _, name := range strings.Split(string(raw), "\x00") {
				if name != "" {
					old[name] = ""
				}
			}
		}
	}
	names := make([]string, 0, len(old))
	for name := range old {
		names = append(names, name)
	}
	sort.Strings(names)
	return names[:min(200, len(names))]
}

func applyOverlay(target string, state snapshot) error {
	root, err := os.OpenRoot(target)
	if err != nil {
		return err
	}
	defer root.Close()
	// Delete first so a file may become a directory or vice versa.
	for _, c := range state.Changes {
		if !safePath(c.Path) || sensitive(c.Path) {
			return ErrUnavailable
		}
		if c.Kind == "D" {
			if e := root.Remove(c.Path); e != nil && !errors.Is(e, os.ErrNotExist) {
				return e
			}
		}
	}
	for _, c := range state.Changes {
		if c.Kind == "D" {
			continue
		}
		if hash(c.Data) != c.Digest {
			return ErrUnavailable
		}
		if err := root.MkdirAll(filepath.Dir(c.Path), 0755); err != nil {
			return err
		}
		if err := root.Remove(c.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		f, err := root.OpenFile(c.Path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		_, err = f.Write(c.Data)
		if err == nil {
			err = f.Chmod(c.Mode.Perm())
		}
		closeErr := f.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}

// Preview reads only the pinned overlay or a bounded blob from the original
// commit. Local edits made after the turn are never substituted for missing data.
func (s *Store) Preview(ctx context.Context, thread, run, dir, version string) (string, error) {
	s.load()
	s.mu.Lock()
	r := s.rows[key(thread, run)]
	s.mu.Unlock()
	if r.Dir != dir || r.Before != version {
		return "", ErrStale
	}
	snap, err := s.read(r)
	if err != nil {
		return "", err
	}
	current, err := revision(ctx, dir)
	if err != nil || current.Repo != snap.Repo {
		return "", ErrUnavailable
	}
	skipped := make(map[string]bool, len(snap.Skipped))
	for _, f := range snap.Skipped {
		skipped[f.Path] = true
	}
	overlay := map[string]change{}
	for _, c := range snap.Changes {
		overlay[c.Path] = c
	}
	names := slices.Clone(r.Changed)
	if len(names) == 0 {
		for _, item := range snap.Changes {
			names = append(names, item.Path)
		}
	}
	var buf strings.Builder
	for _, name := range names[:min(len(names), 12)] {
		if !safePath(name) || sensitive(name) || skipped[name] {
			continue
		}
		var raw []byte
		if c, ok := overlay[name]; ok {
			if c.Kind == "D" {
				continue
			}
			raw = c.Data
		} else {
			spec := snap.Head + ":" + name
			size, e := git(ctx, dir, "cat-file", "-s", spec)
			if e != nil {
				continue
			}
			n, e := strconv.Atoi(strings.TrimSpace(string(size)))
			if e != nil || n > fileLimit {
				continue
			}
			raw, e = git(ctx, dir, "cat-file", "blob", spec)
			if e != nil {
				continue
			}
		}
		if !utf8.Valid(raw) || bytes.Contains(raw, []byte{0}) || bytes.Contains(raw, []byte("PRIVATE KEY-----")) {
			continue
		}
		buf.WriteString("── " + name + " ──\n")
		text := []rune(string(raw))
		buf.WriteString(string(text[:min(len(text), 2400)]))
		if len(text) > 2400 {
			buf.WriteString("\n…")
		}
		buf.WriteString("\n\n")
		if buf.Len() >= 16000 {
			break
		}
	}
	return buf.String(), nil
}

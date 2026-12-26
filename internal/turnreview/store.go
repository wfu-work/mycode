package turnreview

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

const retention = 14 * 24 * time.Hour
const budget = 128 << 20

type Review struct {
	ThreadID  string   `json:"thread_id"`
	RunID     string   `json:"run_id"`
	MessageID string   `json:"message_id"`
	Version   string   `json:"version"`
	Before    string   `json:"before"`
	Head      string   `json:"head"`
	Branch    string   `json:"branch"`
	Files     []File   `json:"files,omitempty"`
	Skipped   []File   `json:"skipped,omitempty"`
	Changed   []string `json:"changed,omitempty"`
	State     string   `json:"state"`
	Outcome   string   `json:"outcome,omitempty"`
	Check     string   `json:"check,omitempty"`
	ExitCode  *int     `json:"exit_code,omitempty"`
	Verified  string   `json:"verified,omitempty"`
	Available bool     `json:"available"`
	Tracked   bool     `json:"tracked"`
	Stale     bool     `json:"stale"`
	Created   int64    `json:"created"`
}
type record struct {
	Review
	Source   Source
	Required bool
	Dir      string
	Blob     string
	Size     int64
	Overlap  bool
	resumed  bool // reopened from a persisted in-flight desktop run
}
type Tracking struct {
	Enabled bool   `json:"enabled"`
	Check   string `json:"check"`
}
type Store struct {
	dir      string
	once     sync.Once
	mu       sync.Mutex
	rows     map[string]record
	tracking map[string]Tracking
	active   map[string]string
}

var profiles sync.Map

func For(profile string) *Store {
	if profile == "" {
		return nil
	}
	if b, ok := profiles.Load(profile); ok {
		return b.(*Store)
	}
	b, _ := profiles.LoadOrStore(profile, New(profile))
	return b.(*Store)
}
func New(profile string) *Store {
	return &Store{dir: filepath.Join(filepath.Dir(profile), "turn-reviews-"+hash([]byte(filepath.Base(profile)))[:12]), rows: map[string]record{}, tracking: map[string]Tracking{}, active: map[string]string{}}
}
func key(thread, run string) string    { return hash([]byte(thread + "\x00" + run)) }
func (s *Store) file(id string) string { return filepath.Join(s.dir, id) }
func (s *Store) load() {
	s.once.Do(func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		entries, _ := os.ReadDir(s.dir)
		for _, entry := range entries {
			name := entry.Name()
			if !strings.HasSuffix(name, ".json") || entry.Type()&os.ModeSymlink != 0 {
				continue
			}
			data, err := os.ReadFile(s.file(name))
			if err != nil {
				continue
			}
			if name == "tracked.json" {
				var tracked map[string]Tracking
				if json.Unmarshal(data, &tracked) == nil && tracked != nil {
					s.tracking = tracked
				}
				continue
			}
			var r record
			if json.Unmarshal(data, &r) == nil && key(r.ThreadID, r.RunID)+".json" == name {
				if r.State == "running" {
					r.State = "failed"
					r.Outcome = "interrupted"
					r.resumed = true
				}
				s.rows[key(r.ThreadID, r.RunID)] = r
			}
		}
		s.prune()
		for _, entry := range entries {
			if id, ok := strings.CutSuffix(entry.Name(), ".blob"); ok && s.rows[id].Blob == "" {
				_ = os.Remove(s.file(entry.Name()))
			}
		}
	})
}

func (s *Store) write(name string, b []byte) error {
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(s.dir, ".save-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), s.file(name))
}

func (s *Store) save(r record) error {
	id := key(r.ThreadID, r.RunID)
	b, err := json.Marshal(r)
	if err == nil {
		err = s.write(id+".json", b)
	}
	if err != nil {
		return err
	}
	s.rows[id] = r
	return nil
}

func (s *Store) prune() {
	var ids []string
	var total int64
	for id, r := range s.rows {
		total += r.Size
		if _, ok := s.active[id]; !ok {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return s.rows[ids[i]].Created < s.rows[ids[j]].Created })
	cutoff := time.Now().Add(-retention).UnixNano()
	for _, id := range ids {
		r := s.rows[id]
		if len(s.rows) <= 512 && total <= budget && r.Created >= cutoff {
			break
		}
		_ = os.Remove(s.file(id + ".json"))
		_ = os.Remove(s.file(id + ".blob"))
		total -= r.Size
		delete(s.rows, id)
	}
}

func (s *Store) Track(thread string, t Tracking) error {
	if s == nil || thread == "" || len(t.Check) > 256 || strings.ContainsAny(t.Check, "\n\r\x00") {
		return ErrUnavailable
	}
	s.load()
	s.mu.Lock()
	defer s.mu.Unlock()
	t.Check = strings.TrimSpace(t.Check)
	old := s.tracking[thread]
	if t.Enabled {
		s.tracking[thread] = t
	} else {
		delete(s.tracking, thread)
	}
	b, _ := json.Marshal(s.tracking)
	if err := s.write("tracked.json", b); err != nil {
		s.tracking[thread] = old
		return err
	}
	return nil
}
func (s *Store) Tracking(thread string) Tracking {
	if s == nil {
		return Tracking{}
	}
	s.load()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tracking[thread]
}

func (s *Store) Begin(ctx context.Context, thread, run, message, dir string, workflow bool) {
	s.BeginChecked(ctx, thread, run, message, dir, workflow, "", Source{})
}

func (s *Store) BeginChecked(ctx context.Context, thread, run, message, dir string, workflow bool, check string, source Source) {
	if s == nil || thread == "" || run == "" || dir == "" {
		return
	}
	s.load()
	id := key(thread, run)
	info := record{Review: Review{ThreadID: thread, RunID: run, MessageID: message, Created: time.Now().UnixNano(), State: "running", Tracked: workflow}, Dir: dir}
	s.mu.Lock()
	if _, ok := s.rows[id]; ok {
		s.mu.Unlock()
		return
	}
	info.Source = source
	info.Check = s.tracking[thread].Check
	if workflow && check != "" {
		info.Required = true
		info.Check = check
	}
	for other, path := range s.active {
		if dir == path {
			row := s.rows[other]
			row.Overlap = true
			s.rows[other] = row
			info.Overlap = true
		}
	}
	s.rows[id] = info
	s.active[id] = dir
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	// Never include the review store or its worktrees in a snapshot.
	var state snapshot
	var err error = ErrUnavailable
	if relative, e := filepath.Rel(dir, s.dir); e == nil && !filepath.IsLocal(relative) {
		state, err = capture(ctx, dir, true)
	}
	if err == nil {
		info.Head = state.Head
		info.Branch = state.Branch
		info.Before = state.version()
		info.Skipped = state.Skipped
		for _, item := range state.Changes {
			info.Files = append(info.Files, item.File)
		}
		data, _ := json.Marshal(state)
		if s.write(id+".blob", data) == nil {
			info.Blob = hash(data)
			info.Size = int64(len(data))
			info.Available = true
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := s.rows[id]
	if cur.State != "running" {
		return
	}
	info.Overlap = cur.Overlap
	if s.save(info) != nil {
		info.Available = false
		s.rows[id] = info
	}
	s.prune()
}

func (s *Store) read(r record) (snapshot, error) {
	if !r.Available || r.Blob == "" {
		return snapshot{}, ErrUnavailable
	}
	data, err := os.ReadFile(s.file(key(r.ThreadID, r.RunID) + ".blob"))
	var snap snapshot
	if err != nil || hash(data) != r.Blob || json.Unmarshal(data, &snap) != nil || snap.version() != r.Before {
		return snapshot{}, ErrUnavailable
	}
	return snap, nil
}

func (s *Store) checkVersion(ctx context.Context, dir string) string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	state, err := capture(ctx, dir, false)
	if err != nil || !state.complete() {
		return ""
	}
	return state.version()
}

// Codex reports the shell invocation instead of the raw script. Only
// recognize a single literal argument to a normal executing shell. In
// particular, display labels, no-execute flags and trailing args aren't proof.
var checkShell = regexp.MustCompile(`^(?:(?:/bin|/usr/bin|/opt/homebrew/bin)/)?(?:zsh|bash|sh) -(?:lc|c) `)

func matchesCheck(command, want string) bool {
	command = strings.TrimSpace(command)
	if want == "" {
		return false
	}
	if command == want {
		return true
	}
	prefix := checkShell.FindString(command)
	if prefix == "" {
		return false
	}
	script := command[len(prefix):]
	if len(script) != len(want)+2 || script[1:len(script)-1] != want || script[0] != script[len(script)-1] {
		return false
	}
	switch script[0] {
	case '\'':
		return !strings.ContainsRune(want, '\'')
	case '"':
		return !strings.ContainsAny(want, "\"\\$\x60")
	}
	return false
}

// Observe an actual command result, never prose. A configured check must match
// exactly. No command is executed by the review service.
func (s *Store) Check(ctx context.Context, thread, run, command string, code int) {
	if s == nil {
		return
	}
	id := key(thread, run)
	s.mu.Lock()
	r, ok := s.rows[id]
	s.mu.Unlock()
	if !ok || r.State != "running" {
		return
	}
	if !matchesCheck(command, r.Check) {
		return
	}
	version := s.checkVersion(ctx, r.Dir)
	s.mu.Lock()
	defer s.mu.Unlock()
	if cur := s.rows[id]; cur.State == "running" {
		cur.ExitCode = &code
		cur.Verified = version
		s.rows[id] = cur
	}
}

// Called from the common turn completion event, outside the UI and engine
// locks. Repeated events cannot revive an accepted turn.
func (s *Store) Finish(thread, run, outcome string, hasResult bool) bool {
	if s == nil || run == "" {
		return false
	}
	s.load()
	id := key(thread, run)
	s.mu.Lock()
	r := s.rows[id]
	if r.State != "running" && !r.resumed {
		s.mu.Unlock()
		return false
	}
	r.resumed = false
	r.State = "finishing"
	s.rows[id] = r
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	before, err := s.read(r)
	after, e := capture(ctx, r.Dir, false)
	if e == nil && err == nil {
		r.Changed = changed(ctx, r.Dir, before, after)
		if after.complete() {
			r.Version = after.version()
		}
	}
	if outcome == "" && r.Source.Version != "" && (r.Version == "" || (after.contentVersion() != r.Source.Content) != r.Source.Editable || !s.sourceCurrent(ctx, r.Source)) {
		outcome = "session_changed"
	}
	r.Outcome = outcome
	switch {
	case outcome != "", r.Required && (r.ExitCode == nil || *r.ExitCode != 0 || r.Verified != r.Version):
		r.State = "failed"
	case r.Source.Intermediate:
		r.State = "idle"
	case len(r.Changed) > 0 || hasResult:
		r.State = "review"
	default:
		r.State = "idle"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	r.Overlap = s.rows[id].Overlap
	if r.Overlap {
		r.Version = ""
	}
	delete(s.active, id)
	if s.save(r) != nil {
		r.Available = false
		r.Version = ""
		s.rows[id] = r
	}
	s.prune()
	return true
}

func (s *Store) list(thread string) []record {
	var out []record
	for _, r := range s.rows {
		if r.ThreadID == thread {
			r.Tracked = r.Tracked || s.tracking[thread].Enabled
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created > out[j].Created })
	return out
}
func (s *Store) History(ctx context.Context, thread, dir string) []Review {
	if s == nil {
		return nil
	}
	s.load()
	s.mu.Lock()
	s.prune()
	rows := s.list(thread)
	s.mu.Unlock()
	var out []Review
	for i, r := range rows {
		if r.Dir != dir {
			continue
		}
		if fi, err := os.Stat(s.file(key(thread, r.RunID) + ".blob")); err != nil || fi.Size() != r.Size {
			r.Available = false
		}
		if r.State == "review" || r.State == "accepted" {
			r.Stale = i != 0 || !r.Available || r.Version == "" || s.checkVersion(ctx, dir) != r.Version || !s.sourceCurrent(ctx, r.Source)
		}
		out = append(out, r.Review)
	}
	return out
}

// Inbox is an in-memory projection, safe for polling from the live-tasks plugin.
func (s *Store) Inbox() map[string]string {
	result := map[string]string{}
	if s == nil {
		return result
	}
	s.load()
	s.mu.Lock()
	defer s.mu.Unlock()
	latest := map[string]record{}
	for id, t := range s.tracking {
		if t.Enabled {
			result[id] = "tracked"
		}
	}
	for _, r := range s.rows {
		if r.Created > latest[r.ThreadID].Created {
			latest[r.ThreadID] = r
		}
	}
	for id, r := range latest {
		if !r.Tracked && !s.tracking[id].Enabled {
			continue
		}
		result[id] = "tracked"
		if r.State == "failed" || r.State == "review" {
			result[id] = r.State
		}
	}
	return result
}

func (s *Store) Accept(ctx context.Context, thread, run, dir, version string) error {
	if s == nil || version == "" {
		return ErrStale
	}
	s.load()
	id := key(thread, run)
	s.mu.Lock()
	row := s.rows[id]
	s.mu.Unlock()
	if row.Check != "" && (row.Verified != version || row.ExitCode == nil || *row.ExitCode != 0) {
		return ErrStale
	}
	if row.Dir != dir || row.Version != version || row.State != "review" {
		return ErrStale
	}
	if _, err := s.read(row); err != nil || s.checkVersion(ctx, dir) != version || !s.sourceCurrent(ctx, row.Source) {
		return ErrStale
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rows := s.list(thread)
	if len(rows) == 0 || rows[0].RunID != run || !rows[0].Tracked || s.rows[id].State != "review" || !s.sourceCurrentLocked(row.Source) {
		return ErrStale
	}
	for _, path := range s.active {
		if path == dir {
			return ErrStale
		}
	}
	row.State = "accepted"
	return s.save(row)
}

type Fork struct{ Path, Branch, Head string }

// Fork creates a fresh branch at the saved commit. Only the new checkout is
// written, and the caller registers it as an ordinary, idle worktree thread.
func (s *Store) Fork(ctx context.Context, thread, run, dir, before string) (Fork, error) {
	if s == nil {
		return Fork{}, ErrUnavailable
	}
	s.load()
	s.mu.Lock()
	r, ok := s.rows[key(thread, run)]
	s.mu.Unlock()
	if !ok || r.Dir != dir || before == "" || r.Before != before || r.Created < time.Now().Add(-retention).UnixNano() {
		return Fork{}, ErrStale
	}
	state, err := s.read(r)
	if err != nil {
		return Fork{}, err
	}
	now, err := revision(ctx, dir)
	if err != nil || now.Repo != state.Repo {
		return Fork{}, ErrUnavailable
	}
	base := filepath.Join(filepath.Dir(s.dir), "review-worktrees")
	if err := os.MkdirAll(base, 0700); err != nil {
		return Fork{}, err
	}
	target, err := os.MkdirTemp(base, "turn-")
	if err != nil {
		return Fork{}, err
	}
	f := Fork{target, "mycode/" + filepath.Base(target), state.Head}
	if _, err = git(ctx, dir, "worktree", "add", "-b", f.Branch, target, state.Head); err != nil {
		_ = os.Remove(target)
		return Fork{}, err
	}
	if err = applyOverlay(target, state); err != nil {
		f.Discard(dir)
		return Fork{}, err
	}
	return f, nil
}
func (f Fork) Discard(dir string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := git(ctx, dir, "worktree", "remove", "--force", f.Path); err == nil {
		_, _ = git(ctx, dir, "update-ref", "-d", "refs/heads/"+f.Branch, f.Head)
	}
}

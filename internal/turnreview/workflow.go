package turnreview

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// Input is resolved by the host from the finished predecessor. No client
// supplied path, revision or patch is accepted.
type Input struct {
	state snapshot
	Source
}

// Source is kept in the private review record. The input may be accepted
// only while the reviewed implementation is still the current version.
type Source struct {
	Thread, Run, Dir, Version, Content string
	Editable, Intermediate             bool
}

func (s *Store) sourceCurrentLocked(src Source) bool {
	if src.Version == "" {
		return true
	}
	return s.sourceChainLocked(src) != nil
}

func (s *Store) sourceChainLocked(src Source) []Source {
	var chain []Source
	for src.Version != "" {
		if len(chain) >= 64 {
			return nil
		}
		rows := s.list(src.Thread)
		if len(rows) == 0 || rows[0].RunID != src.Run || rows[0].Version != src.Version || rows[0].Dir != src.Dir {
			return nil
		}
		for _, dir := range s.active {
			if dir == src.Dir {
				return nil
			}
		}
		chain = append(chain, src)
		src = rows[0].Source
	}
	return chain
}

func (s *Store) sourceCurrent(ctx context.Context, src Source) bool {
	if src.Version == "" {
		return true
	}
	s.mu.Lock()
	chain := s.sourceChainLocked(src)
	s.mu.Unlock()
	for _, prev := range chain {
		if s.checkVersion(ctx, prev.Dir) != prev.Version {
			return false
		}
	}
	return chain != nil
}

func (s *Store) Result(ctx context.Context, thread, run, dir string) (Review, error) {
	if s == nil || run == "" {
		return Review{}, ErrUnavailable
	}
	s.load()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for {
		s.mu.Lock()
		r, ok := s.rows[key(thread, run)]
		s.mu.Unlock()
		if !ok || r.Dir != dir || r.Created < time.Now().Add(-retention).UnixNano() {
			return Review{}, ErrUnavailable
		}
		if r.State != "running" && r.State != "finishing" {
			if !r.Available || r.Version == "" || r.Outcome != "" {
				return Review{}, ErrStale
			}
			return r.Review, nil
		}
		select {
		case <-ctx.Done():
			return Review{}, ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
}

func (s *Store) Input(ctx context.Context, thread, run, dir string) (*Input, error) {
	r, err := s.Result(ctx, thread, run, dir)
	if err != nil {
		return nil, err
	}
	state, err := capture(ctx, dir, false)
	if err != nil || !state.complete() || state.version() != r.Version {
		return nil, ErrStale
	}
	src := Source{Thread: thread, Run: run, Dir: dir, Version: r.Version, Content: state.contentVersion()}
	return &Input{state: state, Source: src}, nil
}

// Stage flags and branch names differ across independent checkouts. Compare
// the actual files, modes, deletions and commit that the agent can read.
func (s snapshot) contentVersion() string {
	s.Index, s.Branch = "", ""
	s.Changes = slices.Clone(s.Changes)
	for i := range s.Changes {
		if s.Changes[i].Kind != "D" {
			s.Changes[i].Kind = "file"
		}
	}
	return s.version()
}

func (in *Input) Matches(ctx context.Context, dir string) bool {
	cur, err := capture(ctx, dir, false)
	return err == nil && cur.complete() && cur.contentVersion() == in.state.contentVersion()
}

// Only newly-created isolated workflow checkouts are written. In particular
// we never apply a patch to an existing worktree on a retry.
func (in *Input) Checkout(ctx context.Context, repo, dir, branch string) (Fork, error) {
	root, err := revision(ctx, repo)
	if err != nil || root.Repo != in.state.Repo || !filepath.IsAbs(dir) {
		return Fork{}, ErrUnavailable
	}
	if err = os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
		return Fork{}, err
	}
	if err = os.Mkdir(dir, 0700); err != nil {
		return Fork{}, err
	}
	f := Fork{Path: dir, Branch: branch, Head: in.state.Head}
	if _, err = git(ctx, repo, "worktree", "add", "-b", branch, dir, f.Head); err != nil {
		_ = os.Remove(dir)
		return Fork{}, err
	}
	if err = applyOverlay(dir, in.state); err != nil || !in.Matches(ctx, dir) {
		f.Discard(repo)
		return Fork{}, ErrStale
	}
	return f, nil
}

package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// Branch is a local branch or an already fetched remote tracking ref. Listing
// and switching do not fetch, pull, reset or stash anything.
type Branch struct {
	Name, Remote string
	InUse        bool // checked out in another worktree
}

func (b Branch) Label() string {
	if b.Remote != "" {
		return b.Remote + "/" + b.Name
	}
	return b.Name
}

type BranchList struct {
	Current, Detached string
	Choices           []Branch
}

func ReadBranches(ctx context.Context, dir string) (BranchList, error) {
	var list BranchList
	dir = expandHome(dir)
	// Only operate on the recorded checkout. If a child repository was
	// removed, never let Git walk up and switch a parent instead.
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		return list, err
	}
	const format = "--format=%(refname)%00%(HEAD)%00%(symref)%00%(if)%(worktreepath)%(then)1%(end)"
	out, err := runGit(ctx, dir, "for-each-ref", "--sort=refname", format, "refs/heads/", "refs/remotes/")
	if err != nil {
		return list, err
	}
	local := map[string]bool{}
	for line := range strings.SplitSeq(out, "\n") {
		f := strings.Split(line, "\x00")
		if len(f) != 4 || f[2] != "" {
			continue
		}
		if name, ok := strings.CutPrefix(f[0], "refs/heads/"); ok {
			current := f[1] == "*"
			if current {
				list.Current = name
			}
			local[name] = true
			list.Choices = append(list.Choices, Branch{Name: name, InUse: !current && f[3] != ""})
		} else if ref, ok := strings.CutPrefix(f[0], "refs/remotes/"); ok {
			remote, name, ok := strings.Cut(ref, "/")
			if ok && name != "" && !local[name] && name != "HEAD" {
				list.Choices = append(list.Choices, Branch{Name: name, Remote: remote})
			}
		}
	}
	if list.Current == "" {
		// The symbolic branch of a newly initialized repo has no ref yet.
		if ref, e := runGit(ctx, dir, "symbolic-ref", "--quiet", "HEAD"); e == nil {
			list.Current = strings.TrimPrefix(strings.TrimSpace(ref), "refs/heads/")
		} else {
			hash, e := runGit(ctx, dir, "rev-parse", "--short", "HEAD")
			if e != nil {
				return BranchList{}, e
			}
			list.Detached = strings.TrimSpace(hash)
		}
	}
	return list, nil
}

var ErrBranchChanged = errors.New("branch is no longer available in this checkout")

func SwitchBranch(ctx context.Context, dir string, target Branch) error {
	if target.Name == "" || target.InUse || strings.HasPrefix(target.Name, "-") {
		return ErrBranchChanged
	}
	list, err := ReadBranches(ctx, dir)
	if err != nil {
		return err
	}
	for _, branch := range list.Choices {
		if target != branch {
			continue
		}
		if target.Remote == "" && list.Current == target.Name {
			return nil
		}
		args := []string{"switch", "--no-guess", "--no-overwrite-ignore"}
		if target.Remote != "" {
			args = append(args, "--track", "-c", target.Name, "--", "refs/remotes/"+target.Label())
		} else {
			args = append(args, "--", target.Name)
		}
		_, err = runGit(ctx, expandHome(dir), args...)
		return err
	}
	return ErrBranchChanged
}

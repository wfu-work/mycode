package git

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// EmptyTreeSHA is Git's well-known empty tree object hash, used as the base
// ref when diffing an initial commit created on an unborn branch.
const EmptyTreeSHA = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"

// ReflogEntry represents one entry from HEAD's reflog.
type ReflogEntry struct {
	SHA     string
	Subject string
}

// HeadReflogCount returns the number of entries currently recorded in HEAD's
// reflog, or 0 when the repository is unborn or reflogs are disabled.
func HeadReflogCount(ctx context.Context, worktreePath string) int {
	wt := expandHome(worktreePath)
	out, err := runGit(ctx, wt, "rev-list", "--walk-reflogs", "--count", "HEAD")
	if err != nil {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// HeadReflogRecent returns the n newest entries from HEAD's reflog in
// chronological order (oldest first, newest last).
func HeadReflogRecent(ctx context.Context, worktreePath string, n int) []ReflogEntry {
	if n <= 0 {
		return nil
	}
	wt := expandHome(worktreePath)
	out, err := runGit(ctx, wt, "log", "-g", "-n", strconv.Itoa(n), "--format=%H%x00%gs", "HEAD")
	if err != nil {
		return nil
	}
	var rev []ReflogEntry
	for _, line := range strings.Split(strings.TrimRight(out, "\r\n"), "\n") {
		if line == "" {
			continue
		}
		sha, subj, ok := strings.Cut(line, "\x00")
		if !ok || strings.TrimSpace(sha) == "" {
			continue
		}
		rev = append(rev, ReflogEntry{
			SHA:     strings.TrimSpace(sha),
			Subject: strings.TrimSpace(subj),
		})
	}
	// git log -g outputs newest-first; reverse so callers walk transitions in order.
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rev
}

// IsLocalCommitReflog reports whether a HEAD reflog subject represents a local
// authoring commit (commit, amend, initial commit, cherry-pick, revert) rather
// than upstream sync, branch switching, reset, or rebase. Git keeps these
// reflog action prefixes in ASCII regardless of locale.
func IsLocalCommitReflog(subject string) bool {
	s := strings.TrimSpace(subject)
	return strings.HasPrefix(s, "commit:") ||
		strings.HasPrefix(s, "commit (initial):") ||
		strings.HasPrefix(s, "commit (amend):") ||
		strings.HasPrefix(s, "commit (cherry-pick):") ||
		strings.HasPrefix(s, "commit (revert):") ||
		strings.HasPrefix(s, "cherry-pick:") ||
		strings.HasPrefix(s, "revert:")
}

// CommitTimestamp returns the Unix committer timestamp (%ct) for rev.
func CommitTimestamp(ctx context.Context, worktreePath, rev string) (int64, bool) {
	rev = strings.TrimSpace(rev)
	if rev == "" {
		return 0, false
	}
	wt := expandHome(worktreePath)
	out, err := runGit(ctx, wt, "show", "-s", "--format=%ct", rev)
	if err != nil {
		return 0, false
	}
	ts, err := strconv.ParseInt(strings.TrimSpace(out), 10, 64)
	if err != nil {
		return 0, false
	}
	return ts, true
}

// HeadSHA returns the current HEAD commit hash for worktreePath, or "" if the
// repository has no commits yet.
func HeadSHA(ctx context.Context, worktreePath string) string {
	wt := expandHome(worktreePath)
	out, err := runGit(ctx, wt, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// IsAncestor reports whether ancestorRef is an ancestor of descendantRef.
func IsAncestor(ctx context.Context, worktreePath, ancestorRef, descendantRef string) bool {
	if strings.TrimSpace(ancestorRef) == "" || strings.TrimSpace(descendantRef) == "" {
		return false
	}
	wt := expandHome(worktreePath)
	_, err := runGit(ctx, wt, "merge-base", "--is-ancestor", ancestorRef, descendantRef)
	return err == nil
}

// StatusAndDiffs inspects uncommitted working-tree edits (staged, unstaged, and
// untracked files) in worktreePath relative to HEAD, returning full old/new
// text for each changed file so MyCode's native DiffView renders live edits.
//
// Intentionally diffs against HEAD rather than merge-base(HEAD, baseBranch):
// worktrees forked from non-default branches (e.g. v2 when repo default is main)
// or switched mid-session would otherwise surface unrelated historical commits
// as modified files even when `git status` is clean.
func StatusAndDiffs(ctx context.Context, worktreePath, _ string) ([]FileChange, error) {
	return diffAgainstRef(ctx, worktreePath, "HEAD")
}

// DiffSinceRef inspects all changes between compareRef and the current working
// tree (including commits created since compareRef, staged/unstaged edits, and
// untracked files). Used to build accurate per-turn changed-file cards even
// when an agent commits its edits inside the same turn.
func DiffSinceRef(ctx context.Context, worktreePath, compareRef string) ([]FileChange, error) {
	ref := strings.TrimSpace(compareRef)
	if ref == "" {
		ref = "HEAD"
	}
	return diffAgainstRef(ctx, worktreePath, ref)
}

// FileDiffAgainstBase looks up a single file's diff between merge-base(HEAD, baseBranch)
// and the current worktree/HEAD. Used as a read-only fallback when the user clicks a
// file row whose edits were already committed on the branch (so StatusAndDiffs vs HEAD
// no longer lists it). Returns (nil, nil) when the file is unchanged relative to base.
func FileDiffAgainstBase(ctx context.Context, worktreePath, baseBranch, relPath string) (*FileChange, error) {
	target := strings.TrimSpace(strings.ReplaceAll(relPath, "\\", "/"))
	target = strings.TrimPrefix(target, "./")
	target = strings.TrimSuffix(target, "/")
	if target == "" {
		return nil, nil
	}
	wt := expandHome(worktreePath)
	if st, err := os.Stat(wt); err != nil || !st.IsDir() {
		return nil, nil
	}
	headSHA := HeadSHA(ctx, wt)
	if headSHA == "" {
		return nil, nil
	}

	candidates := make([]string, 0, 6)
	seenCand := map[string]struct{}{}
	addCand := func(ref string) {
		ref = strings.TrimSpace(ref)
		if ref == "" {
			return
		}
		if _, ok := seenCand[ref]; ok {
			return
		}
		seenCand[ref] = struct{}{}
		candidates = append(candidates, ref)
	}
	if b := strings.TrimSpace(baseBranch); b != "" {
		addCand(b)
		if !strings.HasPrefix(b, "origin/") {
			addCand("origin/" + b)
		}
	}
	addCand("main")
	addCand("origin/main")
	addCand("master")
	addCand("origin/master")

	mergeBase := ""
	for _, cand := range candidates {
		if out, err := runGit(ctx, wt, "--no-optional-locks", "merge-base", "HEAD", cand); err == nil {
			if mb := strings.TrimSpace(out); mb != "" {
				mergeBase = mb
				break
			}
		}
	}
	if mergeBase == "" || mergeBase == headSHA {
		return nil, nil
	}

	diffOut, err := runGit(ctx, wt, "--no-optional-locks", "-c", "core.quotepath=false", "diff", "--name-status", mergeBase)
	if err != nil {
		return nil, err
	}

	type entry struct {
		path string
		kind string
	}
	var exact *entry
	var suffixMatch *entry
	suffixAmbiguous := false
	suffix := "/" + target
	for _, line := range strings.Split(diffOut, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) < 2 {
			continue
		}
		status := fields[0]
		p := strings.TrimSpace(strings.ReplaceAll(fields[len(fields)-1], "\\", "/"))
		p = strings.TrimPrefix(p, "./")
		if p == "" {
			continue
		}
		kind := "M"
		switch {
		case strings.HasPrefix(status, "A"):
			kind = "A"
		case strings.HasPrefix(status, "D"):
			kind = "D"
		}
		if p == target {
			exact = &entry{path: p, kind: kind}
			break
		}
		if strings.HasSuffix(p, suffix) {
			if suffixMatch != nil {
				suffixAmbiguous = true
			} else {
				suffixMatch = &entry{path: p, kind: kind}
			}
		}
	}

	matched := exact
	if matched == nil && !suffixAmbiguous {
		matched = suffixMatch
	}
	if matched == nil {
		return nil, nil
	}

	var oldText, newText string
	if matched.kind != "A" {
		oldText, _ = readDiffBlob(ctx, wt, mergeBase+":"+matched.path)
	}
	if matched.kind != "D" {
		newText, err = readDiffFile(filepath.Join(wt, matched.path))
		if err != nil {
			newText, _ = readDiffBlob(ctx, wt, "HEAD:"+matched.path)
		}
	}
	return &FileChange{
		Name:       filepath.Base(matched.path),
		Path:       matched.path,
		ChangeKind: matched.kind,
		OldContent: oldText,
		NewContent: newText,
	}, nil
}

// DiffBetweenRefs compares two committed trees (fromRef -> toRef) without
// reading uncommitted working-tree files. Supports EmptyTreeSHA as fromRef.
func DiffBetweenRefs(ctx context.Context, worktreePath, fromRef, toRef string) ([]FileChange, error) {
	fromRef = strings.TrimSpace(fromRef)
	toRef = strings.TrimSpace(toRef)
	if fromRef == "" {
		fromRef = EmptyTreeSHA
	}
	if toRef == "" {
		return nil, nil
	}
	wt := expandHome(worktreePath)
	if st, err := os.Stat(wt); err != nil || !st.IsDir() {
		return nil, fmt.Errorf("worktree directory not found: %s", wt)
	}
	diffOut, err := runGit(ctx, wt, "--no-optional-locks", "-c", "core.quotepath=false", "diff", "--name-status", fromRef, toRef)
	if err != nil {
		return nil, err
	}
	var changes []FileChange
	seen := map[string]struct{}{}
	for _, line := range strings.Split(diffOut, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) < 2 {
			continue
		}
		status := fields[0]
		rel := strings.TrimSpace(fields[len(fields)-1])
		if rel == "" {
			continue
		}
		if _, dup := seen[rel]; dup {
			continue
		}
		seen[rel] = struct{}{}
		kind := "M"
		switch {
		case strings.HasPrefix(status, "A"):
			kind = "A"
		case strings.HasPrefix(status, "D"):
			kind = "D"
		}
		var oldText, newText string
		if kind != "A" {
			oldText, _ = readDiffBlob(ctx, wt, fromRef+":"+rel)
		}
		if kind != "D" {
			newText, _ = readDiffBlob(ctx, wt, toRef+":"+rel)
		}
		changes = append(changes, FileChange{
			Name:       filepath.Base(rel),
			Path:       rel,
			ChangeKind: kind,
			OldContent: oldText,
			NewContent: newText,
		})
	}
	return changes, nil
}

func diffAgainstRef(ctx context.Context, worktreePath, compareRef string) ([]FileChange, error) {
	wt := expandHome(worktreePath)
	if st, err := os.Stat(wt); err != nil || !st.IsDir() {
		return nil, fmt.Errorf("worktree directory not found: %s", wt)
	}

	kindByPath := map[string]string{}
	var order []string
	record := func(p, kind string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		if _, exists := kindByPath[p]; !exists {
			order = append(order, p)
		}
		kindByPath[p] = kind
	}

	// 1. Staged + unstaged tracked changes vs compareRef.
	// --no-optional-locks prevents read-only polling from creating index.lock
	// files that can race with concurrent agent git commands or worktree cleanup.
	if diffOut, err := runGit(ctx, wt, "--no-optional-locks", "-c", "core.quotepath=false", "diff", "--name-status", compareRef); err == nil {
		for _, line := range strings.Split(diffOut, "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			fields := strings.Split(line, "\t")
			if len(fields) < 2 {
				continue
			}
			status := fields[0]
			path := fields[len(fields)-1]
			switch {
			case strings.HasPrefix(status, "A"):
				record(path, "A")
			case strings.HasPrefix(status, "D"):
				record(path, "D")
			default:
				record(path, "M")
			}
		}
	}

	// 2. Untracked and working-tree status entries (handles fresh/unborn repos & new files).
	if statusOut, err := runGit(ctx, wt, "--no-optional-locks", "-c", "core.quotepath=false", "status", "--porcelain=v1", "-uall"); err == nil {
		for _, line := range strings.Split(statusOut, "\n") {
			if len(line) < 4 {
				continue
			}
			xy := line[:2]
			path := strings.TrimSpace(line[3:])
			if idx := strings.Index(path, " -> "); idx >= 0 {
				path = path[idx+4:]
			}
			path = strings.Trim(path, `"`)
			if xy == "??" || strings.Contains(xy, "A") {
				if _, exists := kindByPath[path]; !exists {
					record(path, "A")
				}
			} else if strings.Contains(xy, "D") {
				record(path, "D")
			} else {
				record(path, "M")
			}
		}
	}

	var changes []FileChange
	for _, rel := range order {
		kind := kindByPath[rel]
		var oldText, newText string

		if kind != "A" {
			oldText, _ = readDiffBlob(ctx, wt, compareRef+":"+rel)
		}
		if kind != "D" {
			newText, _ = readDiffFile(filepath.Join(wt, rel))
		}

		changes = append(changes, FileChange{
			Name:       filepath.Base(rel),
			Path:       rel,
			ChangeKind: kind,
			OldContent: oldText,
			NewContent: newText,
		})
	}
	return changes, nil
}

func readDiffFile(path string) (string, error) {
	// Opening a FIFO (including a symlink to one) can block a diff worker
	// indefinitely. Check before opening, then verify the opened file too.
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("not a regular file: %s", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err = f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("not a regular file: %s", path)
	}
	return readDiffContent(f, info.Size())
}

func readDiffBlob(ctx context.Context, dir, spec string) (string, error) {
	if strings.ContainsAny(spec, "\r\n") {
		return "", errors.New("invalid multiline git object")
	}
	return withGitBinary(func(bin string) (string, string, error) {
		// Batch mode reports the blob size before its contents in the same process.
		cmd := backgroundCommand(ctx, bin, "cat-file", "--batch=%(objecttype) %(objectsize)")
		cmd.Dir = dir
		cmd.Env = gitCommandEnv()
		cmd.Stdin = strings.NewReader(spec + "\n")
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			return "", "", err
		}
		if err := cmd.Start(); err != nil {
			return "", "", err
		}
		reader := bufio.NewReader(stdout)
		var size int64
		var text string
		if _, err = fmt.Fscanf(reader, "blob %d\n", &size); err == nil {
			text, err = readDiffContent(reader, size)
		}
		// Stop Git before waiting so a truncated blob cannot fill the stdout pipe.
		stopped := false
		if err != nil || size > maxDiffFileBytes {
			stopped = cmd.Process.Kill() == nil
			stdout.Close()
		}
		waitErr := cmd.Wait()
		if ctx.Err() != nil {
			return "", "", ctx.Err()
		}
		if waitErr != nil && !stopped {
			return "", strings.TrimSpace(stderr.String()), waitErr
		}
		return text, strings.TrimSpace(stderr.String()), err
	})
}

func readDiffContent(r io.Reader, size int64) (string, error) {
	if size < 0 {
		return "", errors.New("negative file size")
	}
	n := size
	if size > maxDiffFileBytes {
		n = 4096
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return "", err
	}
	if size > maxDiffFileBytes {
		return fmt.Sprintf("[file truncated: %d bytes]\n", size) + string(b), nil
	}
	if bytes.IndexByte(b, 0) >= 0 {
		return "[binary file]", nil
	}
	return string(b), nil
}

// Commit stages all working-tree changes, commits if needed, and optionally
// pushes to origin/<branch> when push is true and an origin remote exists.
func Commit(ctx context.Context, worktreePath, branch, message string, push bool) (string, error) {
	summary, _, err := CommitWithPushStatus(ctx, worktreePath, branch, message, push)
	return summary, err
}

// CommitWithPushStatus also reports whether the push actually updated the
// remote branch. Git succeeds even when the remote was already up to date.
func CommitWithPushStatus(ctx context.Context, worktreePath, branch, message string, push bool) (string, bool, error) {
	wt := expandHome(worktreePath)
	message = strings.TrimSpace(message)
	if message == "" {
		message = "chore: update " + branch
	}
	if _, err := runGit(ctx, wt, "add", "-A"); err != nil {
		return "", false, fmt.Errorf("git add: %w", err)
	}
	status, err := runGit(ctx, wt, "status", "--porcelain")
	if err != nil {
		return "", false, err
	}
	committed := false
	if strings.TrimSpace(status) != "" {
		if out, err := runGit(ctx, wt, "commit", "-m", message); err != nil {
			return "", false, fmt.Errorf("git commit: %w (%s)", err, strings.TrimSpace(out))
		}
		committed = true
	}

	if !push {
		if committed {
			return "Committed to " + branch, false, nil
		}
		return "Working tree clean", false, nil
	}

	if _, err := runGit(ctx, wt, "remote", "get-url", "origin"); err != nil {
		if committed {
			return "Committed locally (no origin remote configured)", false, nil
		}
		return "Working tree clean (no origin remote configured)", false, nil
	}
	out, err := runGit(ctx, wt, "push", "--porcelain", "-u", "origin", branch)
	if err != nil {
		return "", false, fmt.Errorf("git push: %w (%s)", err, strings.TrimSpace(out))
	}
	updated := false
	for line := range strings.SplitSeq(out, "\n") {
		flag, refs, _ := strings.Cut(line, "\t")
		if (flag == " " || flag == "+" || flag == "*") && strings.HasPrefix(refs, "refs/heads/"+branch+":refs/heads/"+branch+"\t") {
			updated = true
		}
	}
	return "Pushed to origin/" + branch, updated, nil
}

// CommitAndPush stages all working-tree changes, commits if needed, and pushes
// to origin/<branch> when an origin remote is configured.
func CommitAndPush(ctx context.Context, worktreePath, branch, message string) (string, error) {
	return Commit(ctx, worktreePath, branch, message, true)
}

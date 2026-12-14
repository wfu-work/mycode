// Package git provides pure-Go wrappers around the local git CLI for
// MyCode's isolated worktree lifecycle, live diff inspection, commit/push,
// and external editor launching.
package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"mycode/internal/process"
)

var (
	// ErrNotGitRepo indicates the inspected directory is not inside a Git working tree.
	ErrNotGitRepo = errors.New("not a git repository")
	// ErrGitUnavailable indicates the local git executable could not run (missing binary
	// or broken macOS Command Line Tools / xcrun shim).
	ErrGitUnavailable = errors.New("git is unavailable")
)

// RepoInfo describes a validated local Git repository, a plain non-Git folder,
// or a parent workspace directory containing multiple child Git repositories.
type RepoInfo struct {
	Root       string
	Name       string
	BaseBranch string
	Branches   []string
	RemoteHost string
	RemoteSlug string
	IsGit      bool
	RelPath    string     // Slash-separated path relative to parent when listed in SubRepos
	SubRepos   []RepoInfo // Discovered child Git repositories when IsGit is false
}

// WorktreeInfo describes one linked Git worktree returned by `git worktree list`.
type WorktreeInfo struct {
	Path   string
	Branch string
}

// ListWorktrees returns all linked (non-main) Git worktrees attached to repoRoot.
func ListWorktrees(ctx context.Context, repoRoot string) ([]WorktreeInfo, error) {
	root := expandHome(repoRoot)
	out, err := runGit(ctx, root, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	canonicalRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		canonicalRoot = filepath.Clean(root)
	}

	var res []WorktreeInfo
	var curPath, curBranch string
	flush := func() {
		if curPath == "" {
			return
		}
		canon, err := filepath.EvalSymlinks(curPath)
		if err != nil {
			canon = filepath.Clean(curPath)
		}
		// Skip the main repository checkout; only surface isolated task worktrees.
		if canon != canonicalRoot {
			if curBranch == "" {
				curBranch = filepath.Base(curPath)
			}
			res = append(res, WorktreeInfo{Path: curPath, Branch: curBranch})
		}
		curPath, curBranch = "", ""
	}

	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			flush()
			continue
		}
		if strings.HasPrefix(line, "worktree ") {
			curPath = strings.TrimPrefix(line, "worktree ")
		} else if strings.HasPrefix(line, "branch ") {
			ref := strings.TrimPrefix(line, "branch ")
			curBranch = strings.TrimPrefix(ref, "refs/heads/")
		}
	}
	flush()
	return res, nil
}

// FileChange captures old and new file contents for MyCode's native DiffView.
type FileChange struct {
	Name       string
	Path       string
	ChangeKind string // "A", "M", "D"
	OldContent string
	NewContent string
}

const maxDiffFileBytes = 512 * 1024

// InspectRepo validates that dir is inside a local Git repository and returns
// its root path, display name, default branch, and local branches.
func InspectRepo(ctx context.Context, dir string) (RepoInfo, error) {
	abs, err := filepath.Abs(expandHome(dir))
	if err != nil {
		return RepoInfo{}, err
	}
	rootOut, err := runGit(ctx, abs, "rev-parse", "--show-toplevel")
	if err != nil {
		if errors.Is(err, ErrGitUnavailable) {
			return RepoInfo{}, err
		}
		if isNotGitRepoError(err.Error()) {
			return RepoInfo{}, fmt.Errorf("%w: %v", ErrNotGitRepo, err)
		}
		return RepoInfo{}, err
	}
	root := strings.TrimSpace(rootOut)
	name, remoteHost, remoteSlug := repoRemoteMeta(ctx, root)
	base := detectBaseBranch(ctx, root)
	branches := listBranches(ctx, root, base)

	return RepoInfo{
		Root:       root,
		Name:       name,
		BaseBranch: base,
		Branches:   branches,
		RemoteHost: remoteHost,
		RemoteSlug: remoteSlug,
		IsGit:      true,
	}, nil
}

var skipSubRepoScanDirs = map[string]bool{
	"node_modules": true,
	"vendor":       true,
	"target":       true,
	"dist":         true,
	"build":        true,
	"__pycache__":  true,
	"Pods":         true,
	"DerivedData":  true,
	"venv":         true,
	".venv":        true,
}

// InspectWorkspace inspects any existing local directory:
//   - If dir is inside a Git repository, it returns that repository (IsGit=true).
//   - Otherwise it returns the directory itself (IsGit=false) along with any
//     child Git repositories discovered within two directory levels.
func InspectWorkspace(ctx context.Context, dir string) (RepoInfo, error) {
	abs, err := filepath.Abs(expandHome(dir))
	if err != nil {
		return RepoInfo{}, err
	}
	st, err := os.Stat(abs)
	if err != nil {
		return RepoInfo{}, err
	}
	if !st.IsDir() {
		return RepoInfo{}, fmt.Errorf("not a directory: %s", abs)
	}
	if info, err := InspectRepo(ctx, abs); err == nil {
		return info, nil
	} else if errors.Is(err, ErrGitUnavailable) {
		// Propagate broken-git / xcrun errors when the folder is a Git repo or
		// contains child Git repos instead of silently treating it as non-Git.
		if _, gitErr := os.Stat(filepath.Join(abs, ".git")); gitErr == nil || len(DiscoverSubRepoRelPaths(abs)) > 0 {
			return RepoInfo{}, err
		}
	}

	relPaths := DiscoverSubRepoRelPaths(abs)
	var subs []RepoInfo
	seenRoots := map[string]bool{}
	for _, rel := range relPaths {
		childDir := filepath.Join(abs, filepath.FromSlash(rel))
		info, err := InspectRepo(ctx, childDir)
		if err != nil {
			continue
		}
		canon, symErr := filepath.EvalSymlinks(info.Root)
		if symErr != nil {
			canon = filepath.Clean(info.Root)
		}
		if seenRoots[canon] {
			continue
		}
		seenRoots[canon] = true
		info.RelPath = rel
		subs = append(subs, info)
	}
	name := filepath.Base(abs)
	if name == "" || name == "." || name == string(filepath.Separator) {
		name = abs
	}
	return RepoInfo{
		Root:     abs,
		Name:     name,
		IsGit:    false,
		SubRepos: subs,
	}, nil
}

// DiscoverSubRepoRelPaths returns sorted slash-separated relative paths of
// child Git repositories directly under workspaceRoot (up to depth 2), stopping
// descent inside discovered repositories and skipping hidden/build directories.
func DiscoverSubRepoRelPaths(workspaceRoot string) []string {
	abs, err := filepath.Abs(expandHome(workspaceRoot))
	if err != nil {
		return nil
	}
	const (
		maxDepth       = 2
		maxVisitedDirs = 500
	)
	visited := 0
	var rels []string
	var walk func(curDir, relPrefix string, depth int)
	walk = func(curDir, relPrefix string, depth int) {
		if depth > maxDepth || visited >= maxVisitedDirs {
			return
		}
		entries, err := os.ReadDir(curDir)
		if err != nil {
			return
		}
		for _, ent := range entries {
			if visited >= maxVisitedDirs {
				return
			}
			name := ent.Name()
			if strings.HasPrefix(name, ".") || skipSubRepoScanDirs[name] {
				continue
			}
			full := filepath.Join(curDir, name)
			isDir := ent.IsDir()
			if !isDir && ent.Type()&os.ModeSymlink != 0 {
				if st, statErr := os.Stat(full); statErr == nil && st.IsDir() {
					isDir = true
				}
			}
			if !isDir {
				continue
			}
			visited++
			rel := name
			if relPrefix != "" {
				rel = relPrefix + "/" + name
			}
			if _, err := os.Stat(filepath.Join(full, ".git")); err == nil {
				rels = append(rels, rel)
				continue // Do not descend into a discovered Git repo.
			}
			if depth < maxDepth {
				walk(full, rel, depth+1)
			}
		}
	}
	walk(abs, "", 1)
	sort.Strings(rels)
	return rels
}

// MultiRepoStatusAndDiffs aggregates uncommitted working-tree diffs across
// child Git repositories under workspaceRoot, prefixing each FileChange.Path
// with its slash-separated sub-repo relative path (e.g. "api/server.go").
func MultiRepoStatusAndDiffs(ctx context.Context, workspaceRoot string, subRepoRels []string) ([]FileChange, error) {
	root := expandHome(workspaceRoot)
	if st, err := os.Stat(root); err != nil || !st.IsDir() {
		return nil, fmt.Errorf("workspace directory not found: %s", root)
	}
	rels := subRepoRels
	if len(rels) == 0 {
		rels = DiscoverSubRepoRelPaths(root)
	}
	if len(rels) == 0 {
		return nil, nil
	}
	var all []FileChange
	for _, rel := range rels {
		cleanRel := strings.Trim(filepath.ToSlash(strings.TrimSpace(rel)), "/")
		if cleanRel == "" {
			continue
		}
		subDir := filepath.Join(root, filepath.FromSlash(cleanRel))
		changes, err := diffAgainstRef(ctx, subDir, "HEAD")
		if err != nil {
			continue
		}
		for _, ch := range changes {
			ch.Path = cleanRel + "/" + strings.TrimPrefix(filepath.ToSlash(ch.Path), "./")
			all = append(all, ch)
		}
	}
	return all, nil
}

// MultiRepoFileDiffAgainstBase looks up a committed branch diff for relPath
// inside the matching child Git repository under workspaceRoot.
func MultiRepoFileDiffAgainstBase(ctx context.Context, workspaceRoot string, subRepoRels []string, relPath string) (*FileChange, error) {
	target := strings.TrimPrefix(strings.TrimSpace(strings.ReplaceAll(relPath, "\\", "/")), "./")
	if target == "" {
		return nil, nil
	}
	root := expandHome(workspaceRoot)
	rels := subRepoRels
	if len(rels) == 0 {
		rels = DiscoverSubRepoRelPaths(root)
	}
	for _, rel := range rels {
		cleanRel := strings.Trim(filepath.ToSlash(strings.TrimSpace(rel)), "/")
		if cleanRel == "" {
			continue
		}
		prefix := cleanRel + "/"
		if !strings.HasPrefix(target, prefix) {
			continue
		}
		inner := strings.TrimPrefix(target, prefix)
		ch, err := FileDiffAgainstBase(ctx, filepath.Join(root, filepath.FromSlash(cleanRel)), "", inner)
		if err != nil || ch == nil {
			return ch, err
		}
		ch.Path = prefix + strings.TrimPrefix(filepath.ToSlash(ch.Path), "./")
		return ch, nil
	}
	return nil, nil
}

func repoRemoteMeta(ctx context.Context, root string) (displayName, host, slug string) {
	displayName = filepath.Base(root)
	remote, err := runGit(ctx, root, "remote", "get-url", "origin")
	if err == nil {
		raw := strings.TrimSpace(remote)
		host, slug = ParseGitRemote(raw)
		if slug != "" && (displayName == "" || displayName == "." || displayName == string(filepath.Separator)) {
			parts := strings.Split(slug, "/")
			displayName = parts[len(parts)-1]
		}
	}
	return displayName, host, slug
}

// ParseGitRemote extracts the normalized lowercase host (e.g. "github.com",
// "gitlab.com") and repository path slug (e.g. "owner/repo" or
// "group/sub/repo") from an SSH or HTTP(S) Git remote URL.
func ParseGitRemote(remote string) (host, slug string) {
	remote = strings.TrimSpace(remote)
	remote = strings.TrimSuffix(remote, "/")
	remote = strings.TrimSuffix(remote, ".git")
	if remote == "" {
		return "", ""
	}
	// SCP-like SSH syntax: git@github.com:owner/repo
	if !strings.Contains(remote, "://") {
		if at := strings.Index(remote, "@"); at >= 0 {
			rest := remote[at+1:]
			if colon := strings.Index(rest, ":"); colon > 0 {
				h := strings.ToLower(strings.TrimSpace(rest[:colon]))
				h = strings.TrimPrefix(h, "www.")
				p := strings.Trim(rest[colon+1:], "/")
				if h != "" && strings.Count(p, "/") >= 1 {
					return h, p
				}
			}
		}
		return "", ""
	}
	// Scheme URL: https://github.com/owner/repo or ssh://git@gitlab.com:22/group/sub/repo
	idx := strings.Index(remote, "://")
	rest := remote[idx+3:]
	slash := strings.Index(rest, "/")
	if slash <= 0 {
		return "", ""
	}
	authority := rest[:slash]
	if at := strings.LastIndex(authority, "@"); at >= 0 {
		authority = authority[at+1:]
	}
	if colon := strings.Index(authority, ":"); colon > 0 {
		authority = authority[:colon]
	}
	h := strings.ToLower(strings.TrimSpace(authority))
	h = strings.TrimPrefix(h, "www.")
	p := strings.Trim(rest[slash+1:], "/")
	if h == "" || strings.Count(p, "/") < 1 {
		return "", ""
	}
	return h, p
}

func detectBaseBranch(ctx context.Context, root string) string {
	if out, err := runGit(ctx, root, "symbolic-ref", "--short", "refs/remotes/origin/HEAD"); err == nil {
		b := strings.TrimPrefix(strings.TrimSpace(out), "origin/")
		if b != "" {
			return b
		}
	}
	if out, err := runGit(ctx, root, "branch", "--show-current"); err == nil {
		if b := strings.TrimSpace(out); b != "" {
			return b
		}
	}
	for _, cand := range []string{"main", "master"} {
		if _, err := runGit(ctx, root, "rev-parse", "--verify", cand); err == nil {
			return cand
		}
	}
	return "main"
}

func listBranches(ctx context.Context, root, base string) []string {
	out, err := runGit(ctx, root, "branch", "--format=%(refname:short)")
	if err != nil {
		return []string{base}
	}
	seen := map[string]bool{}
	var res []string
	if base != "" {
		seen[base] = true
		res = append(res, base)
	}
	for _, line := range strings.Split(out, "\n") {
		b := strings.TrimSpace(line)
		if b == "" || seen[b] {
			continue
		}
		seen[b] = true
		res = append(res, b)
	}
	if len(res) == 0 {
		return []string{"main"}
	}
	return res
}

// CreateWorktree creates an isolated Git worktree on a new branch forked from
// baseBranch, optionally symlinks .env files and executes setup.sh. If the
// requested branch or worktree directory already exists, it picks a unique
// non-colliding suffix and returns the actual (branch, worktreePath) created.
func CreateWorktree(ctx context.Context, repoRoot, worktreePath, branch, baseBranch string, runSetup bool) (string, string, []string, error) {
	root := expandHome(repoRoot)
	wt := expandHome(worktreePath)
	// Require an absolute worktree path so swapped arguments (e.g. a branch name
	// like "main" passed as worktreePath) fail fast instead of creating a stray
	// directory inside repoRoot.
	if !filepath.IsAbs(wt) {
		return branch, wt, nil, fmt.Errorf("worktree path must be absolute: %q", worktreePath)
	}
	if err := os.MkdirAll(filepath.Dir(wt), 0o755); err != nil {
		return branch, wt, nil, fmt.Errorf("create worktree parent: %w", err)
	}

	// Ensure neither the local branch name nor the target worktree directory
	// collides with an existing worktree (common when prompts share a slug).
	finalBranch, finalWt := resolveUniqueBranchAndPath(ctx, root, branch, wt)

	startPoint := resolveStartPoint(ctx, root, baseBranch)
	var logs []string
	var args []string
	if startPoint != "" {
		args = []string{"worktree", "add", "-b", finalBranch, finalWt, startPoint}
	} else {
		// Unborn repository (no commits yet): create an orphan worktree explicitly.
		args = []string{"worktree", "add", "--orphan", "-b", finalBranch, finalWt}
	}
	logs = append(logs, "[worktree] git "+strings.Join(args, " "))
	if out, err := runGit(ctx, root, args...); err != nil {
		return finalBranch, finalWt, logs, fmt.Errorf("git worktree add: %w (%s)", err, strings.TrimSpace(out))
	}

	if runSetup {
		// Symlink common untracked env files into the new worktree like Orca.
		for _, envName := range []string{".env", ".env.local"} {
			src := filepath.Join(root, envName)
			dst := filepath.Join(finalWt, envName)
			if st, err := os.Stat(src); err == nil && !st.IsDir() {
				if _, err := os.Lstat(dst); os.IsNotExist(err) {
					if err := os.Symlink(src, dst); err == nil {
						logs = append(logs, fmt.Sprintf("[setup] linked %s -> %s", envName, dst))
					}
				}
			}
		}

		for _, scriptRel := range []string{".mycode/setup.sh", ".orca/setup.sh", "setup.sh"} {
			script := filepath.Join(finalWt, scriptRel)
			if st, err := os.Stat(script); err == nil && !st.IsDir() {
				setupCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
				cmd, err := process.ShellScript(setupCtx, script)
				var out []byte
				if err == nil {
					cmd.Dir = finalWt
					out, err = cmd.CombinedOutput()
				}
				cancel()
				if err != nil {
					logs = append(logs, fmt.Sprintf("[setup] %s failed: %v", scriptRel, err))
				} else {
					logs = append(logs, fmt.Sprintf("[setup] ran %s", scriptRel))
					if trimmed := strings.TrimSpace(string(out)); trimmed != "" {
						logs = append(logs, trimmed)
					}
				}
				break
			}
		}
	}

	return finalBranch, finalWt, logs, nil
}

func resolveUniqueBranchAndPath(ctx context.Context, root, branch, wt string) (string, string) {
	pathExists := func(p string) bool {
		_, err := os.Lstat(p)
		return err == nil
	}
	if !branchExists(ctx, root, branch) && !pathExists(wt) {
		return branch, wt
	}
	for i := 2; i <= 99; i++ {
		suf := fmt.Sprintf("-%d", i)
		candBranch := branch + suf
		candWt := wt + suf
		if !branchExists(ctx, root, candBranch) && !pathExists(candWt) {
			return candBranch, candWt
		}
	}
	suf := fmt.Sprintf("-%d", time.Now().Unix()%100000)
	return branch + suf, wt + suf
}

func branchExists(ctx context.Context, root, branch string) bool {
	_, err := runGit(ctx, root, "show-ref", "--verify", "--quiet", "refs/heads/"+branch)
	return err == nil
}

func resolveStartPoint(ctx context.Context, root, baseBranch string) string {
	candidates := []string{}
	if baseBranch != "" {
		candidates = append(candidates, baseBranch, "origin/"+baseBranch)
	}
	candidates = append(candidates, "HEAD")
	for _, ref := range candidates {
		if _, err := runGit(ctx, root, "rev-parse", "--verify", ref); err == nil {
			return ref
		}
	}
	return ""
}

var (
	gitBinMu              sync.RWMutex
	gitBinCached          string
	gitFallbackCandidates = defaultGitFallbacks(runtime.GOOS)
)

func defaultGitFallbacks(goos string) []string {
	switch goos {
	case "darwin":
		// Standalone Git binaries that do not depend on Apple's /usr/bin/git xcrun shim.
		return []string{
			"/opt/homebrew/bin/git",
			"/usr/local/bin/git",
			"/opt/local/bin/git",
			"/Applications/Xcode.app/Contents/Developer/usr/bin/git",
			"/Library/Developer/CommandLineTools/usr/bin/git",
		}
	case "linux":
		return []string{
			"/usr/local/bin/git",
			"/usr/bin/git",
			"/home/linuxbrew/.linuxbrew/bin/git",
		}
	default:
		return nil
	}
}

func cachedGitBinary() string {
	gitBinMu.RLock()
	defer gitBinMu.RUnlock()
	return gitBinCached
}

func setCachedGitBinary(path string) {
	gitBinMu.Lock()
	gitBinCached = path
	gitBinMu.Unlock()
}

func resetGitBinaryCacheForTest() {
	setCachedGitBinary("")
}

func isXCRunError(msg string) bool {
	low := strings.ToLower(msg)
	return strings.Contains(low, "xcrun: error:") ||
		strings.Contains(low, "libxcrun.dylib") ||
		strings.Contains(low, "xcode-select: error:") ||
		strings.Contains(low, "xcode-select: note: no developer tools")
}

func isNotGitRepoError(msg string) bool {
	low := strings.ToLower(msg)
	return strings.Contains(low, "not a git repository") ||
		strings.Contains(low, "must be run in a work tree")
}

func isExecutableFile(p string) bool {
	if strings.TrimSpace(p) == "" {
		return false
	}
	fi, err := os.Stat(p)
	if err != nil || fi.IsDir() {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	return fi.Mode()&0o111 != 0
}

func sameBinaryPath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	ca, errA := filepath.EvalSymlinks(a)
	if errA != nil {
		ca = filepath.Clean(a)
	}
	cb, errB := filepath.EvalSymlinks(b)
	if errB != nil {
		cb = filepath.Clean(b)
	}
	return ca == cb
}

func gitCommandEnv() []string {
	// Keep LC_CTYPE/LANG intact for UTF-8 paths while forcing canonical English
	// git diagnostic messages (so error classification works under non-English locales).
	base := os.Environ()
	env := make([]string, 0, len(base)+3)
	for _, kv := range base {
		if strings.HasPrefix(kv, "LC_ALL=") || strings.HasPrefix(kv, "LC_MESSAGES=") || strings.HasPrefix(kv, "LANGUAGE=") {
			continue
		}
		env = append(env, kv)
	}
	return append(env,
		"GIT_TERMINAL_PROMPT=0",
		"LC_MESSAGES=C",
		"LANGUAGE=C",
	)
}

func runGitBinary(ctx context.Context, bin, dir string, args ...string) (string, string, error) {
	cmd := backgroundCommand(ctx, bin, args...)
	cmd.Dir = dir
	cmd.Env = gitCommandEnv()
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		return stdout.String(), msg, err
	}
	return stdout.String(), "", nil
}

func formatGitExecError(err error, msg string) error {
	if msg != "" {
		return fmt.Errorf("%w: %s", err, msg)
	}
	return err
}

func runGit(ctx context.Context, dir string, args ...string) (string, error) {
	return withGitBinary(func(bin string) (string, string, error) {
		return runGitBinary(ctx, bin, dir, args...)
	})
}

func withGitBinary(run func(bin string) (string, string, error)) (string, error) {
	bin := cachedGitBinary()
	if bin == "" {
		if looked, err := exec.LookPath("git"); err == nil {
			bin = looked
		} else {
			for _, cand := range gitFallbackCandidates {
				if isExecutableFile(cand) {
					bin = cand
					setCachedGitBinary(cand)
					break
				}
			}
			if bin == "" {
				return "", fmt.Errorf("%w: %v", ErrGitUnavailable, err)
			}
		}
	}

	out, msg, err := run(bin)
	if err == nil {
		return out, nil
	}

	// On macOS, /usr/bin/git is an Apple xcrun shim that can fail after OS
	// upgrades (e.g. "unable to load libxcrun") even when a standalone Git
	// binary is installed via Homebrew or Xcode. Retry against known fallbacks
	// and cache the first working binary.
	if isXCRunError(msg) {
		for _, cand := range gitFallbackCandidates {
			if sameBinaryPath(cand, bin) || !isExecutableFile(cand) {
				continue
			}
			fbOut, fbMsg, fbErr := run(cand)
			if fbErr == nil {
				setCachedGitBinary(cand)
				return fbOut, nil
			}
			if !isXCRunError(fbMsg) {
				// Candidate executed real git (e.g. returned a normal repo error); cache it.
				setCachedGitBinary(cand)
				return fbOut, formatGitExecError(fbErr, fbMsg)
			}
		}
		return out, fmt.Errorf("%w: macOS Command Line Tools (xcrun) failed (%s). Run \"xcode-select --install\" or install Git via Homebrew", ErrGitUnavailable, msg)
	}

	if errors.Is(err, exec.ErrNotFound) {
		setCachedGitBinary("")
		return out, fmt.Errorf("%w: %v", ErrGitUnavailable, err)
	}
	return out, formatGitExecError(err, msg)
}

func expandHome(p string) string {
	if !strings.HasPrefix(p, "~/") {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return p
	}
	return filepath.Join(home, p[2:])
}

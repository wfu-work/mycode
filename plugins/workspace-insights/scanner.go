package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

type workspaceReader interface {
	WorkspaceInfo(ctx context.Context) (*sidecar.WorkspaceSnapshot, error)
	ReadWorkspaceFile(ctx context.Context, root, relPath string, maxBytes int64) ([]byte, error)
}

type kvStore interface {
	KVGet(ctx context.Context, collection, key string) ([]byte, int64, bool, error)
	KVPut(ctx context.Context, collection, key string, value []byte, expectedVer *int64, ttlSeconds int64) (int64, error)
}

type gitRunner interface {
	RunGit(ctx context.Context, dir string, args ...string) (string, error)
}

type cacheInspector interface {
	ScanCaches(ctx context.Context, repoPath string, cfg insightsConfig) []cacheDirItem
	RemoveCacheDir(absPath string) error
}

type realGitRunner struct{}

func (realGitRunner) RunGit(ctx context.Context, dir string, args ...string) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, 3500*time.Millisecond)
	defer cancel()
	full := append([]string{"-C", dir}, args...)
	cmd := exec.CommandContext(cctx, "git", full...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return stdout.String(), errors.New(msg)
	}
	return stdout.String(), nil
}

type cacheCandidate struct {
	RelPath   string
	Category  string
	Ecosystem string // "frontend", "mobile", "systems"
}

// Strict whitelist of safe-to-regenerate build artifact and dependency cache directories.
var cacheWhitelist = []cacheCandidate{
	{RelPath: "node_modules", Category: "Node 依赖", Ecosystem: "frontend"},
	{RelPath: ".next", Category: "Next.js 构建", Ecosystem: "frontend"},
	{RelPath: ".nuxt", Category: "Nuxt 构建", Ecosystem: "frontend"},
	{RelPath: ".turbo", Category: "Turbo 缓存", Ecosystem: "frontend"},
	{RelPath: "dist", Category: "构建产物", Ecosystem: "frontend"},
	{RelPath: "out", Category: "构建产物", Ecosystem: "frontend"},
	{RelPath: "build", Category: "构建产物", Ecosystem: "mobile"},
	{RelPath: ".gradle", Category: "Gradle 缓存", Ecosystem: "mobile"},
	{RelPath: "android/build", Category: "Android 构建", Ecosystem: "mobile"},
	{RelPath: "android/app/build", Category: "Android APK 构建", Ecosystem: "mobile"},
	{RelPath: "ios/build", Category: "iOS 构建", Ecosystem: "mobile"},
	{RelPath: "target", Category: "Rust / Maven 构建", Ecosystem: "systems"},
	{RelPath: "__pycache__", Category: "Python 字节码", Ecosystem: "systems"},
	{RelPath: ".pytest_cache", Category: "Pytest 缓存", Ecosystem: "systems"},
	{RelPath: ".venv", Category: "Python 虚拟环境", Ecosystem: "systems"},
	{RelPath: ".cache", Category: "本地缓存", Ecosystem: "systems"},
}

var cacheWhitelistMap = func() map[string]cacheCandidate {
	m := make(map[string]cacheCandidate, len(cacheWhitelist))
	for _, c := range cacheWhitelist {
		m[filepath.ToSlash(filepath.Clean(c.RelPath))] = c
	}
	return m
}()

var forbiddenCustomCacheRoots = map[string]bool{
	".git":       true,
	".hg":        true,
	".svn":       true,
	".env":       true,
	".ssh":       true,
	".github":    true,
	".gitlab":    true,
	"src":        true,
	"internal":   true,
	"cmd":        true,
	"pkg":        true,
	"app":        true,
	"lib":        true,
	"docs":       true,
	"config":     true,
	"migrations": true,
	"scripts":    true,
	"test":       true,
	"tests":      true,
	"plugins":    true,
	"sdk":        true,
	"tools":      true,
}

func parseCSVTokens(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	repl := strings.NewReplacer("，", ",", "\n", ",", "\r", ",", ";", ",", "；", ",")
	parts := strings.Split(repl.Replace(raw), ",")
	seen := make(map[string]bool, len(parts))
	var out []string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		key := strings.ToLower(p)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, p)
	}
	return out
}

// sanitizeExtraCacheDirs validates user-specified relative cache paths against traversal
// and sensitive source/VCS directories so cleanup stays strictly bounded to safe caches.
func sanitizeExtraCacheDirs(raw []string) []string {
	seen := make(map[string]bool, len(raw))
	var out []string
	for _, entry := range raw {
		s := strings.TrimSpace(strings.ReplaceAll(entry, "\\", "/"))
		s = strings.TrimSuffix(s, "/")
		if s == "" || strings.HasPrefix(s, "/") || strings.Contains(s, ":") {
			continue
		}
		if strings.ContainsAny(s, "*?\"'<>|\x00") {
			continue
		}
		cleaned := filepath.ToSlash(filepath.Clean(s))
		if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.Contains(cleaned, "/../") || strings.HasSuffix(cleaned, "/..") {
			continue
		}
		segs := strings.Split(cleaned, "/")
		if len(segs) == 0 || len(segs) > 3 {
			continue
		}
		first := strings.ToLower(segs[0])
		if forbiddenCustomCacheRoots[first] || strings.HasPrefix(first, ".env") {
			continue
		}
		if seen[cleaned] {
			continue
		}
		seen[cleaned] = true
		out = append(out, cleaned)
		if len(out) >= 16 {
			break
		}
	}
	return out
}

func isCacheEcosystemEnabled(eco string, cfg insightsConfig) bool {
	switch eco {
	case "frontend":
		return cfg.CacheEcoFrontend
	case "mobile":
		return cfg.CacheEcoMobile
	case "systems":
		return cfg.CacheEcoSystems
	default:
		return true
	}
}

func isCacheProtected(relPath string, cfg insightsConfig) bool {
	norm := filepath.ToSlash(filepath.Clean(strings.TrimSpace(relPath)))
	if cfg.ProtectNodeModules && norm == "node_modules" {
		return true
	}
	if cfg.ProtectVenv && norm == ".venv" {
		return true
	}
	return false
}

type cacheDirItem struct {
	RepoName  string
	RepoPath  string
	RelPath   string
	AbsPath   string
	Category  string
	SizeBytes int64
	Capped    bool
	Protected bool
}

type realCacheInspector struct{}

func (realCacheInspector) ScanCaches(ctx context.Context, repoPath string, cfg insightsConfig) []cacheDirItem {
	if strings.TrimSpace(repoPath) == "" {
		return nil
	}
	info, err := os.Stat(repoPath)
	if err != nil || !info.IsDir() {
		return nil
	}
	maxEntries := cfg.CacheMaxEntries
	if maxEntries <= 0 {
		maxEntries = 25000
	}
	minBytes := int64(cfg.MinCacheItemMB) * 1024 * 1024

	candidates := make([]cacheCandidate, 0, len(cacheWhitelist)+len(cfg.ExtraCacheDirs))
	seenRel := make(map[string]bool, len(cacheWhitelist)+len(cfg.ExtraCacheDirs))
	for _, cand := range cacheWhitelist {
		if !isCacheEcosystemEnabled(cand.Ecosystem, cfg) {
			continue
		}
		norm := filepath.ToSlash(filepath.Clean(cand.RelPath))
		seenRel[norm] = true
		candidates = append(candidates, cand)
	}
	for _, extra := range sanitizeExtraCacheDirs(cfg.ExtraCacheDirs) {
		if seenRel[extra] {
			continue
		}
		seenRel[extra] = true
		candidates = append(candidates, cacheCandidate{
			RelPath:   extra,
			Category:  "自定义缓存",
			Ecosystem: "custom",
		})
	}

	var out []cacheDirItem
	for _, cand := range candidates {
		if ctx.Err() != nil {
			break
		}
		abs := filepath.Join(repoPath, filepath.FromSlash(cand.RelPath))
		st, err := os.Lstat(abs)
		if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			continue
		}
		sz, capped := measureDirSizeBounded(ctx, abs, maxEntries)
		if sz <= 0 || (minBytes > 0 && sz < minBytes) {
			continue
		}
		out = append(out, cacheDirItem{
			RepoPath:  repoPath,
			RelPath:   cand.RelPath,
			AbsPath:   abs,
			Category:  cand.Category,
			SizeBytes: sz,
			Capped:    capped,
			Protected: isCacheProtected(cand.RelPath, cfg),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].SizeBytes > out[j].SizeBytes
	})
	return out
}

func (realCacheInspector) RemoveCacheDir(absPath string) error {
	return os.RemoveAll(absPath)
}

func measureDirSizeBounded(ctx context.Context, root string, maxEntries int) (int64, bool) {
	var total int64
	entries := 0
	capped := false
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if ctx.Err() != nil {
			capped = true
			return fs.SkipAll
		}
		entries++
		if maxEntries > 0 && entries > maxEntries {
			capped = true
			return fs.SkipAll
		}
		if d.IsDir() || d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		if fi, statErr := d.Info(); statErr == nil {
			total += fi.Size()
		}
		return nil
	})
	return total, capped
}

// verifySafeCacheTarget strictly verifies that absTarget is a whitelisted (and non-protected)
// cache directory inside one of the explicitly registered MyCode workspace repositories.
func verifySafeCacheTarget(repos []repoInsight, absTarget string, cfg insightsConfig) (cacheDirItem, error) {
	cleanTarget, err := filepath.Abs(strings.TrimSpace(absTarget))
	if err != nil || cleanTarget == "" {
		return cacheDirItem{}, errors.New("invalid cache target path")
	}
	extraAllowed := make(map[string]bool)
	for _, e := range sanitizeExtraCacheDirs(cfg.ExtraCacheDirs) {
		extraAllowed[e] = true
	}
	for _, r := range repos {
		cleanRoot, err := filepath.Abs(strings.TrimSpace(r.Path))
		if err != nil || cleanRoot == "" {
			continue
		}
		rel, err := filepath.Rel(cleanRoot, cleanTarget)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		slashRel := filepath.ToSlash(filepath.Clean(rel))
		cand, ok := cacheWhitelistMap[slashRel]
		if !ok {
			if extraAllowed[slashRel] {
				cand = cacheCandidate{RelPath: slashRel, Category: "自定义缓存", Ecosystem: "custom"}
			} else {
				return cacheDirItem{}, fmt.Errorf("path %q is not in safe cache whitelist", slashRel)
			}
		}
		if isCacheProtected(slashRel, cfg) {
			return cacheDirItem{}, fmt.Errorf("path %q is protected from deletion by settings", slashRel)
		}
		for _, item := range r.Caches {
			if filepath.ToSlash(filepath.Clean(item.RelPath)) == slashRel {
				return item, nil
			}
		}
		return cacheDirItem{
			RepoName: r.Name,
			RepoPath: cleanRoot,
			RelPath:  cand.RelPath,
			AbsPath:  filepath.Join(cleanRoot, filepath.FromSlash(cand.RelPath)),
			Category: cand.Category,
		}, nil
	}
	return cacheDirItem{}, errors.New("cache target is outside registered workspace repositories")
}

type insightsConfig struct {
	// Tab 1: Diagnostics & Scan Scope
	CacheWarnMB         int      `json:"cache_warn_mb"`
	StaleDays           int      `json:"stale_days"`
	BehindWarnCommits   int      `json:"behind_warn_commits"`
	ReportCacheTTLSec   int      `json:"report_cache_ttl_sec"`
	CacheMaxEntries     int      `json:"cache_max_entries"`
	IgnoreNonGitFolders bool     `json:"ignore_non_git_folders"`
	IgnoredRepos        []string `json:"ignored_repos"`

	// Tab 2: Build Cache Audit & Whitelist
	ScanCaches         bool     `json:"scan_caches"`
	CacheEcoFrontend   bool     `json:"cache_eco_frontend"`
	CacheEcoMobile     bool     `json:"cache_eco_mobile"`
	CacheEcoSystems    bool     `json:"cache_eco_systems"`
	ProtectNodeModules bool     `json:"protect_node_modules"`
	ProtectVenv        bool     `json:"protect_venv"`
	ExtraCacheDirs     []string `json:"extra_cache_dirs"`
	MinCacheItemMB     int      `json:"min_cache_item_mb"`

	// Tab 3: Engineering Hygiene, AI Review & Git Fetch
	CheckREADME       bool   `json:"check_readme"`
	CheckCI           bool   `json:"check_ci"`
	CheckAIRules      bool   `json:"check_ai_rules"`
	CheckBuildScript  bool   `json:"check_build_script"`
	ReviewFocus       string `json:"review_focus"`
	ReviewExtraPrompt string `json:"review_extra_prompt"`
	FetchPrune        bool   `json:"fetch_prune"`
	FetchTimeoutSec   int    `json:"fetch_timeout_sec"`

	// Tab 4: UI Injection & Display
	FooterSlotMode string `json:"footer_slot_mode"`
	DefaultTab     int    `json:"default_tab"`
	DefaultSort    string `json:"default_sort"`
}

func defaultInsightsConfig() insightsConfig {
	return insightsConfig{
		CacheWarnMB:         500,
		StaleDays:           30,
		BehindWarnCommits:   5,
		ReportCacheTTLSec:   30,
		CacheMaxEntries:     25000,
		IgnoreNonGitFolders: false,
		IgnoredRepos:        nil,

		ScanCaches:         true,
		CacheEcoFrontend:   true,
		CacheEcoMobile:     true,
		CacheEcoSystems:    true,
		ProtectNodeModules: false,
		ProtectVenv:        false,
		ExtraCacheDirs:     nil,
		MinCacheItemMB:     0,

		CheckREADME:       true,
		CheckCI:           true,
		CheckAIRules:      true,
		CheckBuildScript:  true,
		ReviewFocus:       "balanced",
		ReviewExtraPrompt: "",
		FetchPrune:        true,
		FetchTimeoutSec:   15,

		FooterSlotMode: "full",
		DefaultTab:     0,
		DefaultSort:    "health",
	}
}

func normalizeInsightsConfig(cfg insightsConfig) insightsConfig {
	if cfg.CacheWarnMB <= 0 {
		cfg.CacheWarnMB = 500
	}
	if cfg.StaleDays <= 0 {
		cfg.StaleDays = 30
	}
	if cfg.BehindWarnCommits < 0 {
		cfg.BehindWarnCommits = 5
	}
	if cfg.ReportCacheTTLSec < 5 {
		cfg.ReportCacheTTLSec = 30
	}
	if cfg.CacheMaxEntries < 1000 {
		cfg.CacheMaxEntries = 25000
	}
	if cfg.MinCacheItemMB < 0 {
		cfg.MinCacheItemMB = 0
	}
	if cfg.FetchTimeoutSec < 5 {
		cfg.FetchTimeoutSec = 15
	}
	switch cfg.ReviewFocus {
	case "balanced", "pre_commit", "hygiene":
	default:
		cfg.ReviewFocus = "balanced"
	}
	cfg.ReviewExtraPrompt = strings.TrimSpace(cfg.ReviewExtraPrompt)
	switch cfg.FooterSlotMode {
	case "full", "alerts_only", "cache_size", "hidden":
	default:
		cfg.FooterSlotMode = "full"
	}
	if cfg.DefaultTab < 0 || cfg.DefaultTab > 2 {
		cfg.DefaultTab = 0
	}
	switch cfg.DefaultSort {
	case "health", "cache_desc", "recent_commit", "name_asc":
	default:
		cfg.DefaultSort = "health"
	}
	cfg.ExtraCacheDirs = sanitizeExtraCacheDirs(cfg.ExtraCacheDirs)
	cfg.IgnoredRepos = parseCSVTokens(strings.Join(cfg.IgnoredRepos, ","))
	return cfg
}

type repoHealthLevel int

const (
	healthClean repoHealthLevel = iota
	healthDirty
	healthSyncNeeded
	healthAttention
)

type repoInsight struct {
	Index             int
	ID                string
	Name              string
	Path              string
	BaseBranch        string
	CurrentBranch     string
	DetachedHead      bool
	Upstream          string
	NonGit            bool
	StagedCount       int
	ModifiedCount     int
	UntrackedCount    int
	ConflictCount     int
	DirtyFiles        []string
	Ahead             int
	Behind            int
	StashCount        int
	WorktreeCount     int
	LastCommitHash    string
	LastCommitSubject string
	LastCommitAuthor  string
	LastCommitUnix    int64
	RemoteURL         string
	Stacks            []string
	GoVersion         string
	PkgManager        string
	HasREADME         bool
	HasCI             bool
	HasAIRules        bool
	HasBuildScript    bool
	PreviewDocRel     string
	Caches            []cacheDirItem
	CacheBytes        int64
	CacheCapped       bool
	Health            repoHealthLevel
	Issues            []string
	IsActive          bool
}

func (r repoInsight) DirtyTotal() int {
	return r.StagedCount + r.ModifiedCount + r.UntrackedCount + r.ConflictCount
}

func (r repoInsight) NeedsSync() bool {
	return !r.NonGit && (r.Ahead > 0 || r.Behind > 0)
}

func (r repoInsight) HygieneScore(cfg insightsConfig) (int, int) {
	score := 0
	total := 1
	if !r.NonGit {
		score++
	}
	if cfg.CheckREADME {
		total++
		if r.HasREADME {
			score++
		}
	}
	if cfg.CheckBuildScript {
		total++
		if r.HasBuildScript {
			score++
		}
	}
	if cfg.CheckCI {
		total++
		if r.HasCI {
			score++
		}
	}
	if cfg.CheckAIRules {
		total++
		if r.HasAIRules {
			score++
		}
	}
	return score, total
}

type workspaceReport struct {
	ScannedAt          time.Time
	ActiveThreadID     string
	ActiveWorktreePath string
	AllRepoNames       []string
	IgnoredCount       int
	Repos              []repoInsight
	GitCount           int
	FolderCount        int
	TotalWorktrees     int
	DirtyRepoCount     int
	TotalModified      int
	TotalUntracked     int
	TotalConflicts     int
	SyncRepoCount      int
	TotalAhead         int
	TotalBehind        int
	TotalStashes       int
	AttentionRepoCount int
	TotalCacheBytes    int64
	TotalCacheDirs     int
	AllCaches          []cacheDirItem
	StackCounts        map[string]int
}

type parsedGitStatus struct {
	Branch         string
	Detached       bool
	Upstream       string
	Ahead          int
	Behind         int
	StagedCount    int
	ModifiedCount  int
	UntrackedCount int
	ConflictCount  int
	DirtyFiles     []string
}

func parseGitStatusPorcelainV2(raw string) parsedGitStatus {
	var res parsedGitStatus
	lines := strings.Split(raw, "\n")
	for _, line := range lines {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			continue
		}
		switch {
		case strings.HasPrefix(line, "# branch.head "):
			head := strings.TrimSpace(strings.TrimPrefix(line, "# branch.head "))
			if head == "(detached)" {
				res.Detached = true
				res.Branch = "DETACHED"
			} else {
				res.Branch = head
			}
		case strings.HasPrefix(line, "# branch.upstream "):
			res.Upstream = strings.TrimSpace(strings.TrimPrefix(line, "# branch.upstream "))
		case strings.HasPrefix(line, "# branch.ab "):
			fields := strings.Fields(strings.TrimPrefix(line, "# branch.ab "))
			for _, f := range fields {
				if strings.HasPrefix(f, "+") {
					if n, err := strconv.Atoi(strings.TrimPrefix(f, "+")); err == nil {
						res.Ahead = n
					}
				} else if strings.HasPrefix(f, "-") {
					if n, err := strconv.Atoi(strings.TrimPrefix(f, "-")); err == nil {
						res.Behind = n
					}
				}
			}
		case strings.HasPrefix(line, "1 "), strings.HasPrefix(line, "2 "):
			// "1 XY sub mH mI mW hH hI path" or "2 XY ... path\torigPath"
			parts := strings.SplitN(line, " ", 9)
			if len(parts) >= 2 && len(parts[1]) == 2 {
				xy := parts[1]
				if xy[0] != '.' {
					res.StagedCount++
				}
				if xy[1] != '.' {
					res.ModifiedCount++
				}
			}
			if len(parts) >= 9 && len(res.DirtyFiles) < 6 {
				p := parts[8]
				if idx := strings.IndexByte(p, '\t'); idx > 0 {
					p = p[:idx]
				}
				res.DirtyFiles = append(res.DirtyFiles, p)
			}
		case strings.HasPrefix(line, "u "):
			res.ConflictCount++
			parts := strings.SplitN(line, " ", 11)
			if len(parts) >= 11 && len(res.DirtyFiles) < 6 {
				res.DirtyFiles = append(res.DirtyFiles, parts[10])
			}
		case strings.HasPrefix(line, "? "):
			res.UntrackedCount++
			p := strings.TrimSpace(strings.TrimPrefix(line, "? "))
			if p != "" && len(res.DirtyFiles) < 6 {
				res.DirtyFiles = append(res.DirtyFiles, p)
			}
		}
	}
	return res
}

func normalizeGitRemoteWebURL(raw string) string {
	u := strings.TrimSpace(raw)
	if u == "" {
		return ""
	}
	// SCP-like SSH syntax: git@github.com:org/repo.git
	if strings.HasPrefix(u, "git@") {
		rest := strings.TrimPrefix(u, "git@")
		if colon := strings.IndexByte(rest, ':'); colon > 0 {
			host := rest[:colon]
			path := strings.TrimSuffix(rest[colon+1:], ".git")
			if isKnownGitWebHost(host) {
				return "https://" + host + "/" + strings.TrimPrefix(path, "/")
			}
		}
		return ""
	}
	if strings.HasPrefix(u, "ssh://git@") {
		rest := strings.TrimPrefix(u, "ssh://git@")
		if slash := strings.IndexByte(rest, '/'); slash > 0 {
			host := rest[:slash]
			if colon := strings.IndexByte(host, ':'); colon > 0 {
				host = host[:colon]
			}
			path := strings.TrimSuffix(rest[slash+1:], ".git")
			if isKnownGitWebHost(host) {
				return "https://" + host + "/" + strings.TrimPrefix(path, "/")
			}
		}
		return ""
	}
	if strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "http://") {
		return strings.TrimSuffix(u, ".git")
	}
	return ""
}

func isKnownGitWebHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	return h == "github.com" || h == "gitlab.com" || h == "gitee.com" || h == "bitbucket.org" ||
		strings.HasSuffix(h, ".github.com") || strings.Contains(h, "gitlab")
}

func parseGoVersionFromMod(data []byte) string {
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "go ") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				return fields[1]
			}
		}
	}
	return ""
}

func detectPackageJSONMeta(data []byte) (extraStacks []string, hasScripts bool) {
	var pkg struct {
		Dependencies    map[string]string `json:"dependencies"`
		DevDependencies map[string]string `json:"devDependencies"`
		Scripts         map[string]string `json:"scripts"`
	}
	if err := json.Unmarshal(data, &pkg); err != nil {
		return nil, false
	}
	hasDep := func(names ...string) bool {
		for _, n := range names {
			if _, ok := pkg.Dependencies[n]; ok {
				return true
			}
			if _, ok := pkg.DevDependencies[n]; ok {
				return true
			}
		}
		return false
	}
	if hasDep("next") {
		extraStacks = append(extraStacks, "Next.js")
	} else if hasDep("react", "react-dom") {
		extraStacks = append(extraStacks, "React")
	}
	if hasDep("vue", "nuxt") {
		extraStacks = append(extraStacks, "Vue")
	}
	if hasDep("typescript") {
		extraStacks = append(extraStacks, "TypeScript")
	}
	return extraStacks, len(pkg.Scripts) > 0
}

type insightsEngine struct {
	mu              sync.Mutex
	reader          workspaceReader
	kv              kvStore
	git             gitRunner
	cache           cacheInspector
	now             func() time.Time
	cfg             insightsConfig
	cfgLoaded       bool
	cachedReport    *workspaceReport
	activeTab       int // 0 = 健康总览, 1 = 缓存审计, 2 = 技术栈与规范
	tabInitialized  bool
	repoFilter      int // 0 = 全部, 1 = 有改动, 2 = 待同步, 3 = 缓存较大, 4 = 健康
	pendingCleanAbs string
	settingsTab     int // 0 = 体检阈值, 1 = 缓存与白名单, 2 = 规范与AI, 3 = 界面与维护
	settingsRev     int
}

func newInsightsEngine(rd workspaceReader, kv kvStore, gr gitRunner, ci cacheInspector) *insightsEngine {
	if gr == nil {
		gr = realGitRunner{}
	}
	if ci == nil {
		ci = realCacheInspector{}
	}
	return &insightsEngine{
		reader:      rd,
		kv:          kv,
		git:         gr,
		cache:       ci,
		now:         time.Now,
		cfg:         defaultInsightsConfig(),
		settingsRev: 1,
	}
}

func (e *insightsEngine) loadConfig(ctx context.Context) insightsConfig {
	e.mu.Lock()
	if e.cfgLoaded {
		cfg := e.cfg
		e.mu.Unlock()
		return cfg
	}
	kv := e.kv
	e.mu.Unlock()

	cfg := defaultInsightsConfig()
	if kv != nil {
		if raw, _, found, err := kv.KVGet(ctx, "settings", "insights_cfg"); err == nil && found && len(raw) > 0 {
			_ = json.Unmarshal(raw, &cfg)
		}
	}
	cfg = normalizeInsightsConfig(cfg)

	e.mu.Lock()
	e.cfg = cfg
	e.cfgLoaded = true
	if !e.tabInitialized {
		e.activeTab = cfg.DefaultTab
		e.tabInitialized = true
	}
	e.mu.Unlock()
	return cfg
}

func (e *insightsEngine) saveConfig(ctx context.Context, next insightsConfig) {
	next = normalizeInsightsConfig(next)
	e.mu.Lock()
	e.cfg = next
	e.cfgLoaded = true
	e.cachedReport = nil
	e.settingsRev++
	kv := e.kv
	e.mu.Unlock()

	if kv != nil {
		if b, err := json.Marshal(next); err == nil {
			_, _ = kv.KVPut(ctx, "settings", "insights_cfg", b, nil, 0)
		}
	}
}

func (e *insightsEngine) invalidateCache() {
	e.mu.Lock()
	e.cachedReport = nil
	e.mu.Unlock()
}

func (e *insightsEngine) getReport(ctx context.Context, force bool) *workspaceReport {
	cfg := e.loadConfig(ctx)
	now := e.now()
	ttl := time.Duration(cfg.ReportCacheTTLSec) * time.Second
	if ttl <= 0 {
		ttl = 30 * time.Second
	}

	e.mu.Lock()
	if !force && e.cachedReport != nil && now.Sub(e.cachedReport.ScannedAt) < ttl {
		rep := e.cachedReport
		e.mu.Unlock()
		return rep
	}
	rd := e.reader
	e.mu.Unlock()

	rep := e.scanAll(ctx, rd, cfg, now)

	e.mu.Lock()
	e.cachedReport = rep
	e.mu.Unlock()
	return rep
}

func (e *insightsEngine) scanAll(ctx context.Context, rd workspaceReader, cfg insightsConfig, now time.Time) *workspaceReport {
	rep := &workspaceReport{
		ScannedAt:   now,
		StackCounts: make(map[string]int),
	}
	if rd == nil {
		return rep
	}
	snap, err := rd.WorkspaceInfo(ctx)
	if err != nil || snap == nil {
		return rep
	}
	rep.ActiveThreadID = snap.ActiveThreadID
	rep.ActiveWorktreePath = strings.TrimSpace(snap.ActiveWorktreePath)
	if len(snap.Repos) == 0 {
		return rep
	}

	ignoredSet := make(map[string]bool, len(cfg.IgnoredRepos))
	for _, name := range cfg.IgnoredRepos {
		ignoredSet[strings.ToLower(strings.TrimSpace(name))] = true
	}

	activeList := make([]sidecar.RepoSummary, 0, len(snap.Repos))
	rep.AllRepoNames = make([]string, 0, len(snap.Repos))
	for _, r := range snap.Repos {
		rep.AllRepoNames = append(rep.AllRepoNames, r.Name)
		if ignoredSet[strings.ToLower(strings.TrimSpace(r.Name))] || (cfg.IgnoreNonGitFolders && r.NonGit) {
			rep.IgnoredCount++
			continue
		}
		activeList = append(activeList, r)
	}
	if len(activeList) == 0 {
		return rep
	}

	results := make([]repoInsight, len(activeList))
	sem := make(chan struct{}, 6)
	var wg sync.WaitGroup

	for i, r := range activeList {
		wg.Add(1)
		go func(idx int, summary sidecar.RepoSummary) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			results[idx] = e.inspectSingleRepo(ctx, rd, idx, summary, rep.ActiveWorktreePath, cfg, now)
		}(i, r)
	}
	wg.Wait()

	rep.Repos = results
	for i := range rep.Repos {
		it := &rep.Repos[i]
		if it.NonGit {
			rep.FolderCount++
		} else {
			rep.GitCount++
		}
		rep.TotalWorktrees += it.WorktreeCount
		if it.DirtyTotal() > 0 {
			rep.DirtyRepoCount++
		}
		rep.TotalModified += it.StagedCount + it.ModifiedCount
		rep.TotalUntracked += it.UntrackedCount
		rep.TotalConflicts += it.ConflictCount
		if it.NeedsSync() {
			rep.SyncRepoCount++
		}
		rep.TotalAhead += it.Ahead
		rep.TotalBehind += it.Behind
		rep.TotalStashes += it.StashCount
		if it.Health == healthAttention {
			rep.AttentionRepoCount++
		}
		rep.TotalCacheBytes += it.CacheBytes
		rep.TotalCacheDirs += len(it.Caches)
		for _, c := range it.Caches {
			c.RepoName = it.Name
			rep.AllCaches = append(rep.AllCaches, c)
		}
		seenStack := make(map[string]bool)
		for _, st := range it.Stacks {
			if st == "General" || seenStack[st] {
				continue
			}
			seenStack[st] = true
			rep.StackCounts[st]++
		}
	}

	sort.Slice(rep.AllCaches, func(i, j int) bool {
		return rep.AllCaches[i].SizeBytes > rep.AllCaches[j].SizeBytes
	})
	return rep
}

func (e *insightsEngine) inspectSingleRepo(
	ctx context.Context,
	rd workspaceReader,
	idx int,
	r sidecar.RepoSummary,
	activeWorktree string,
	cfg insightsConfig,
	now time.Time,
) repoInsight {
	ins := repoInsight{
		Index:      idx,
		ID:         r.ID,
		Name:       r.Name,
		Path:       r.Path,
		BaseBranch: strings.TrimSpace(r.BaseBranch),
		NonGit:     r.NonGit,
	}
	if ins.BaseBranch == "" {
		if r.NonGit {
			ins.BaseBranch = "—"
		} else {
			ins.BaseBranch = "main"
		}
	}
	ins.CurrentBranch = ins.BaseBranch

	if activeWorktree != "" && r.Path != "" {
		cleanActive := filepath.Clean(activeWorktree)
		cleanRepo := filepath.Clean(r.Path)
		if cleanActive == cleanRepo || strings.HasPrefix(cleanActive, cleanRepo+string(filepath.Separator)) {
			ins.IsActive = true
		}
	}

	// 1. Tech stack & engineering hygiene detection via host workspace.read API
	addStack := func(lbl string) {
		for _, existing := range ins.Stacks {
			if existing == lbl {
				return
			}
		}
		ins.Stacks = append(ins.Stacks, lbl)
	}
	readSmall := func(rel string, maxB int64) ([]byte, bool) {
		data, err := rd.ReadWorkspaceFile(ctx, r.Path, rel, maxB)
		if err != nil || len(data) == 0 {
			return nil, false
		}
		return data, true
	}

	if data, ok := readSmall("go.mod", 512); ok {
		addStack("Go")
		ins.GoVersion = parseGoVersionFromMod(data)
		if ins.PreviewDocRel == "" {
			ins.PreviewDocRel = "go.mod"
		}
	}
	if data, ok := readSmall("package.json", 4096); ok {
		addStack("Node")
		extra, hasScripts := detectPackageJSONMeta(data)
		for _, s := range extra {
			addStack(s)
		}
		if hasScripts {
			ins.HasBuildScript = true
		}
		if ins.PreviewDocRel == "" {
			ins.PreviewDocRel = "package.json"
		}
	}
	if _, ok := readSmall("pnpm-lock.yaml", 64); ok {
		ins.PkgManager = "pnpm"
	} else if _, ok := readSmall("yarn.lock", 64); ok {
		ins.PkgManager = "yarn"
	} else if _, ok := readSmall("bun.lockb", 64); ok {
		ins.PkgManager = "bun"
	} else if _, ok := readSmall("package-lock.json", 64); ok {
		ins.PkgManager = "npm"
	}
	if _, ok := readSmall("Cargo.toml", 256); ok {
		addStack("Rust")
		ins.HasBuildScript = true
	}
	if _, ok := readSmall("pyproject.toml", 256); ok {
		addStack("Python")
	} else if _, ok := readSmall("requirements.txt", 256); ok {
		addStack("Python")
	}
	if _, ok := readSmall("Package.swift", 256); ok {
		addStack("Swift")
	} else if _, ok := readSmall("ios/MyCodeMobile/MyCodeMobileApp.swift", 128); ok {
		addStack("Swift/iOS")
	}
	if _, ok := readSmall("build.gradle.kts", 256); ok {
		addStack("Kotlin/Android")
		ins.HasBuildScript = true
	} else if _, ok := readSmall("android/build.gradle.kts", 256); ok {
		addStack("Android")
		ins.HasBuildScript = true
	}
	if _, ok := readSmall("pom.xml", 256); ok {
		addStack("Java/Maven")
		ins.HasBuildScript = true
	}
	if _, ok := readSmall("Makefile", 256); ok {
		addStack("Make")
		ins.HasBuildScript = true
	}
	if _, ok := readSmall("Dockerfile", 256); ok {
		addStack("Docker")
	} else if _, ok := readSmall("docker-compose.yml", 256); ok {
		addStack("Docker")
	}
	for _, readme := range []string{"README.md", "readme.md", "README.zh-CN.md"} {
		if _, ok := readSmall(readme, 128); ok {
			ins.HasREADME = true
			ins.PreviewDocRel = readme
			break
		}
	}
	for _, aiRule := range []string{"AGENTS.md", "CLAUDE.md", ".cursorrules", ".github/copilot-instructions.md"} {
		if _, ok := readSmall(aiRule, 128); ok {
			ins.HasAIRules = true
			break
		}
	}
	for _, ciFile := range []string{".github/workflows/ci.yml", ".github/workflows/ci.yaml", ".github/workflows/test.yml", ".github/workflows/release.yml", ".gitlab-ci.yml"} {
		if _, ok := readSmall(ciFile, 128); ok {
			ins.HasCI = true
			break
		}
	}
	if !ins.HasCI && r.Path != "" {
		if entries, err := os.ReadDir(filepath.Join(r.Path, ".github", "workflows")); err == nil && len(entries) > 0 {
			ins.HasCI = true
		}
	}
	if len(ins.Stacks) == 0 {
		ins.Stacks = []string{"General"}
	}

	// 2. Live Git diagnostics (for real Git repos present on disk or injected stub runner)
	if !r.NonGit && e.git != nil && strings.TrimSpace(r.Path) != "" {
		if rawStatus, err := e.git.RunGit(ctx, r.Path, "status", "--porcelain=v2", "--branch"); err == nil {
			st := parseGitStatusPorcelainV2(rawStatus)
			if st.Branch != "" {
				ins.CurrentBranch = st.Branch
			}
			ins.DetachedHead = st.Detached
			ins.Upstream = st.Upstream
			ins.Ahead = st.Ahead
			ins.Behind = st.Behind
			ins.StagedCount = st.StagedCount
			ins.ModifiedCount = st.ModifiedCount
			ins.UntrackedCount = st.UntrackedCount
			ins.ConflictCount = st.ConflictCount
			ins.DirtyFiles = st.DirtyFiles
		}
		if rawLog, err := e.git.RunGit(ctx, r.Path, "log", "-1", "--format=%h\x1f%s\x1f%ct\x1f%an"); err == nil {
			parts := strings.Split(strings.TrimSpace(rawLog), "\x1f")
			if len(parts) >= 4 {
				ins.LastCommitHash = parts[0]
				ins.LastCommitSubject = parts[1]
				if ts, pErr := strconv.ParseInt(parts[2], 10, 64); pErr == nil {
					ins.LastCommitUnix = ts
				}
				ins.LastCommitAuthor = parts[3]
			}
		}
		if rawStash, err := e.git.RunGit(ctx, r.Path, "stash", "list"); err == nil {
			for _, l := range strings.Split(strings.TrimSpace(rawStash), "\n") {
				if strings.TrimSpace(l) != "" {
					ins.StashCount++
				}
			}
		}
		if rawWT, err := e.git.RunGit(ctx, r.Path, "worktree", "list", "--porcelain"); err == nil {
			wtTotal := 0
			for _, l := range strings.Split(rawWT, "\n") {
				if strings.HasPrefix(l, "worktree ") {
					wtTotal++
				}
			}
			if wtTotal > 1 {
				ins.WorktreeCount = wtTotal - 1
			}
		}
		if rawRemote, err := e.git.RunGit(ctx, r.Path, "remote", "get-url", "origin"); err == nil {
			ins.RemoteURL = normalizeGitRemoteWebURL(rawRemote)
		}
	}

	// 3. Safe regenerable build/dependency cache audit
	if cfg.ScanCaches && e.cache != nil && strings.TrimSpace(r.Path) != "" {
		rawCaches := e.cache.ScanCaches(ctx, r.Path, cfg)
		minBytes := int64(cfg.MinCacheItemMB) * 1024 * 1024
		caches := make([]cacheDirItem, 0, len(rawCaches))
		for _, item := range rawCaches {
			normRel := filepath.ToSlash(filepath.Clean(item.RelPath))
			if cand, ok := cacheWhitelistMap[normRel]; ok && !isCacheEcosystemEnabled(cand.Ecosystem, cfg) {
				continue
			}
			if minBytes > 0 && item.SizeBytes < minBytes {
				continue
			}
			item.RepoName = ins.Name
			item.Protected = item.Protected || isCacheProtected(item.RelPath, cfg)
			ins.CacheBytes += item.SizeBytes
			if item.Capped {
				ins.CacheCapped = true
			}
			caches = append(caches, item)
		}
		ins.Caches = caches
	}

	// 4. Health grading & actionable diagnostic flags
	warnBytes := int64(cfg.CacheWarnMB) * 1024 * 1024
	behindAlert := cfg.BehindWarnCommits > 0 && ins.Behind >= cfg.BehindWarnCommits
	if ins.ConflictCount > 0 {
		ins.Issues = append(ins.Issues, fmt.Sprintf("%d 处合并冲突", ins.ConflictCount))
	}
	if ins.DetachedHead {
		ins.Issues = append(ins.Issues, "处于游离 HEAD 状态")
	}
	if behindAlert {
		ins.Issues = append(ins.Issues, fmt.Sprintf("落后远程 %d 个提交", ins.Behind))
	}
	if ins.CacheBytes >= warnBytes && warnBytes > 0 {
		ins.Issues = append(ins.Issues, fmt.Sprintf("可清理缓存 %s", formatBytes(ins.CacheBytes, ins.CacheCapped)))
	}
	if ins.LastCommitUnix > 0 && cfg.StaleDays > 0 {
		ageDays := int(now.Sub(time.Unix(ins.LastCommitUnix, 0)).Hours() / 24)
		if ageDays >= cfg.StaleDays && ins.DirtyTotal() > 0 {
			ins.Issues = append(ins.Issues, fmt.Sprintf("改动已搁置 %d 天", ageDays))
		}
	}

	switch {
	case ins.ConflictCount > 0 || ins.DetachedHead || behindAlert || (warnBytes > 0 && ins.CacheBytes >= warnBytes*2):
		ins.Health = healthAttention
	case ins.DirtyTotal() > 0:
		ins.Health = healthDirty
	case ins.NeedsSync() || ins.StashCount > 0 || (warnBytes > 0 && ins.CacheBytes >= warnBytes):
		ins.Health = healthSyncNeeded
	default:
		ins.Health = healthClean
	}

	return ins
}

func (e *insightsEngine) fetchRepo(ctx context.Context, repo repoInsight, cfg insightsConfig) error {
	if repo.NonGit || strings.TrimSpace(repo.Path) == "" {
		return errors.New("not a git repository")
	}
	timeoutSec := cfg.FetchTimeoutSec
	if timeoutSec < 5 {
		timeoutSec = 15
	}
	fctx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSec)*time.Second)
	defer cancel()
	args := []string{"fetch", "--all"}
	if cfg.FetchPrune {
		args = append(args, "--prune")
	}
	_, err := e.git.RunGit(fctx, repo.Path, args...)
	return err
}

func formatBytes(b int64, capped bool) string {
	prefix := ""
	if capped {
		prefix = "≥"
	}
	const (
		kb = 1024
		mb = 1024 * kb
		gb = 1024 * mb
	)
	switch {
	case b >= gb:
		return fmt.Sprintf("%s%.2f GB", prefix, float64(b)/float64(gb))
	case b >= mb:
		return fmt.Sprintf("%s%.1f MB", prefix, float64(b)/float64(mb))
	case b >= kb:
		return fmt.Sprintf("%s%.0f KB", prefix, float64(b)/float64(kb))
	default:
		return fmt.Sprintf("%s%d B", prefix, b)
	}
}

func formatRelativeCommitAge(ts int64, now time.Time) (zh, en string) {
	if ts <= 0 {
		return "未知", "unknown"
	}
	d := now.Sub(time.Unix(ts, 0))
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return "刚刚", "just now"
	case d < time.Hour:
		m := int(d.Minutes())
		return fmt.Sprintf("%d 分钟前", m), fmt.Sprintf("%dm ago", m)
	case d < 24*time.Hour:
		h := int(d.Hours())
		return fmt.Sprintf("%d 小时前", h), fmt.Sprintf("%dh ago", h)
	case d < 30*24*time.Hour:
		days := int(d.Hours() / 24)
		return fmt.Sprintf("%d 天前", days), fmt.Sprintf("%dd ago", days)
	default:
		months := int(d.Hours() / 24 / 30)
		return fmt.Sprintf("%d 个月前", months), fmt.Sprintf("%dmo ago", months)
	}
}

func truncateRunes(s string, maxR int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= maxR || maxR <= 1 {
		return s
	}
	return string(r[:maxR-1]) + "…"
}

func buildMarkdownHealthReport(rep *workspaceReport, now time.Time) string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("# 工作区健康报告（%s）\n\n", now.Format("2006-01-02 15:04")))
	b.WriteString(fmt.Sprintf("- **项目总数**：%d（Git 仓库 %d · 普通目录 %d · 额外 Worktree %d）\n", len(rep.Repos), rep.GitCount, rep.FolderCount, rep.TotalWorktrees))
	b.WriteString(fmt.Sprintf("- **未提交改动**：%d 个仓库有改动（修改 %d · 未跟踪 %d · 冲突 %d）\n", rep.DirtyRepoCount, rep.TotalModified, rep.TotalUntracked, rep.TotalConflicts))
	b.WriteString(fmt.Sprintf("- **远程同步**：↑%d 待推送 · ↓%d 落后 · Stash %d\n", rep.TotalAhead, rep.TotalBehind, rep.TotalStashes))
	b.WriteString(fmt.Sprintf("- **可回收构建缓存**：%s（%d 个目录）\n\n", formatBytes(rep.TotalCacheBytes, false), rep.TotalCacheDirs))
	b.WriteString("| 项目 | 分支 | 状态 | 同步 | 可回收缓存 | 技术栈 |\n")
	b.WriteString("| :--- | :--- | :--- | :--- | ---: | :--- |\n")
	for _, r := range rep.Repos {
		statusStr := "干净"
		if r.ConflictCount > 0 {
			statusStr = fmt.Sprintf("冲突 %d", r.ConflictCount)
		} else if r.DirtyTotal() > 0 {
			statusStr = fmt.Sprintf("%d 处改动", r.DirtyTotal())
		} else if r.NonGit {
			statusStr = "非 Git 目录"
		}
		syncStr := "—"
		if !r.NonGit {
			if r.Ahead == 0 && r.Behind == 0 {
				syncStr = "已同步"
			} else {
				syncStr = fmt.Sprintf("↑%d / ↓%d", r.Ahead, r.Behind)
			}
		}
		cacheStr := "—"
		if r.CacheBytes > 0 {
			cacheStr = formatBytes(r.CacheBytes, r.CacheCapped)
		}
		b.WriteString(fmt.Sprintf("| %s | `%s` | %s | %s | %s | %s |\n",
			r.Name, r.CurrentBranch, statusStr, syncStr, cacheStr, strings.Join(r.Stacks, " · ")))
	}
	return b.String()
}

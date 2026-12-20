package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"mycode/internal/process"
)

const (
	defaultNPMRegistryBase = "https://registry.npmjs.org"
	defaultGitHubAPIBase   = "https://api.github.com"
	claudeGCSLatestURL     = "https://storage.googleapis.com/claude-code-dist-86c565f3-f756-42ad-8dfa-d59b1c096819/claude-code-releases/latest"
)

// InstallMethod identifies how a local CLI coding agent was installed so MyCode
// can invoke the matching upgrade mechanism.
type InstallMethod string

const (
	InstallMethodNative       InstallMethod = "native"
	InstallMethodNpm          InstallMethod = "npm"
	InstallMethodPnpm         InstallMethod = "pnpm"
	InstallMethodBun          InstallMethod = "bun"
	InstallMethodYarn         InstallMethod = "yarn"
	InstallMethodHomebrew     InstallMethod = "homebrew"
	InstallMethodHomebrewCask InstallMethod = "homebrew-cask"
	InstallMethodUnknown      InstallMethod = "unknown"
)

// UpdatePlan describes the exact local command MyCode will run to install or upgrade a CLI.
type UpdatePlan struct {
	Provider       Provider
	Method         InstallMethod
	Command        string
	Args           []string
	Env            []string
	DisplayCommand string
}

// AgentUpdateInfo summarizes local version probing and upstream release check
// results for one CLI agent provider.
type AgentUpdateInfo struct {
	Provider        Provider
	Installed       bool
	BinaryPath      string
	InstallMethod   InstallMethod
	CurrentVersion  string
	LatestVersion   string
	UpdateAvailable bool
	ReleaseURL      string
	UpdatePlan      UpdatePlan
	PlanError       string
	CheckError      string
}

// CLIUpdater probes local CLI versions, queries upstream package/release
// endpoints for newer versions, and runs in-place CLI updates with streamed
// logs and process-group cancellation.
type CLIUpdater struct {
	httpClientMu   sync.RWMutex
	HTTPClient     *http.Client
	Registry       *ProviderRegistry
	NPMRegistry    string
	GitHubAPIBase  string
	ClaudeLatest   string
	LookPath       func(string) (string, error)
	ProbeVersionFn func(ctx context.Context, provider Provider, binPath string) (string, error)
	RunUpdateFn    func(ctx context.Context, plan UpdatePlan, onLog func(string)) error
	DetectCLIsFn   func() map[Provider]CLIStatus
	ProbeAuthFn    func(Provider) AuthStatus
}

// SetHTTPClient safely replaces the HTTP client used by CLIUpdater (e.g. when
// applying custom proxy configuration at runtime).
func (u *CLIUpdater) SetHTTPClient(client *http.Client) {
	if u == nil {
		return
	}
	u.httpClientMu.Lock()
	u.HTTPClient = client
	u.httpClientMu.Unlock()
}

func (u *CLIUpdater) registry() *ProviderRegistry {
	if u != nil && u.Registry != nil {
		return u.Registry
	}
	return DefaultRegistry()
}

// NewCLIUpdater constructs a production CLIUpdater with sensible timeouts.
func NewCLIUpdater() *CLIUpdater {
	return NewCLIUpdaterWithRegistry(nil)
}

// NewCLIUpdaterWithRegistry constructs a production CLIUpdater bound to reg.
func NewCLIUpdaterWithRegistry(reg *ProviderRegistry) *CLIUpdater {
	return &CLIUpdater{
		Registry: reg,
		HTTPClient: &http.Client{
			Timeout: 12 * time.Second,
		},
		NPMRegistry:   defaultNPMRegistryBase,
		GitHubAPIBase: defaultGitHubAPIBase,
		ClaudeLatest:  claudeGCSLatestURL,
		LookPath:      ResolveCLI,
	}
}

func (u *CLIUpdater) httpClient() *http.Client {
	if u != nil {
		u.httpClientMu.RLock()
		c := u.HTTPClient
		u.httpClientMu.RUnlock()
		if c != nil {
			return c
		}
	}
	return &http.Client{Timeout: 12 * time.Second}
}

func (u *CLIUpdater) npmBase() string {
	if u != nil && strings.TrimSpace(u.NPMRegistry) != "" {
		return strings.TrimRight(strings.TrimSpace(u.NPMRegistry), "/")
	}
	return defaultNPMRegistryBase
}

func (u *CLIUpdater) githubBase() string {
	if u != nil && strings.TrimSpace(u.GitHubAPIBase) != "" {
		return strings.TrimRight(strings.TrimSpace(u.GitHubAPIBase), "/")
	}
	return defaultGitHubAPIBase
}

func (u *CLIUpdater) claudeGCSURL() string {
	if u != nil && strings.TrimSpace(u.ClaudeLatest) != "" {
		return strings.TrimSpace(u.ClaudeLatest)
	}
	return claudeGCSLatestURL
}

func (u *CLIUpdater) lookPath() func(string) (string, error) {
	if u != nil && u.LookPath != nil {
		return u.LookPath
	}
	return ResolveCLI
}

var (
	semverExtractRe = regexp.MustCompile(`(?i)(?:^|[^0-9A-Za-z.])(?:rust-)?v?(\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?)`)
	ansiEscapeRe    = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)`)
)

// ExtractVersion extracts the first SemVer version string (without leading "v"
// or "rust-v") from CLI `--version` output or release tags.
func ExtractVersion(raw string) string {
	clean := stripANSI(raw)
	m := semverExtractRe.FindStringSubmatch(clean)
	if len(m) < 2 {
		return ""
	}
	return strings.TrimSpace(m[1])
}

func stripANSI(s string) string {
	return ansiEscapeRe.ReplaceAllString(s, "")
}

type parsedSemver struct {
	major int
	minor int
	patch int
	pre   []string
	valid bool
}

func parseAgentSemver(raw string) parsedSemver {
	v := ExtractVersion(raw)
	if v == "" {
		return parsedSemver{}
	}
	var pre []string
	if idx := strings.IndexByte(v, '-'); idx >= 0 {
		preStr := v[idx+1:]
		if preStr != "" {
			pre = strings.Split(preStr, ".")
		}
		v = v[:idx]
	}
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return parsedSemver{}
	}
	maj, e1 := strconv.Atoi(parts[0])
	minV, e2 := strconv.Atoi(parts[1])
	pat, e3 := strconv.Atoi(parts[2])
	if e1 != nil || e2 != nil || e3 != nil || maj < 0 || minV < 0 || pat < 0 {
		return parsedSemver{}
	}
	return parsedSemver{major: maj, minor: minV, patch: pat, pre: pre, valid: true}
}

// CompareSemver compares two SemVer strings, returning -1, 0, or +1.
func CompareSemver(a, b string) int {
	va, vb := parseAgentSemver(a), parseAgentSemver(b)
	if !va.valid && !vb.valid {
		return strings.Compare(strings.TrimSpace(a), strings.TrimSpace(b))
	}
	if !va.valid {
		return -1
	}
	if !vb.valid {
		return 1
	}
	if va.major != vb.major {
		return cmpIntVal(va.major, vb.major)
	}
	if va.minor != vb.minor {
		return cmpIntVal(va.minor, vb.minor)
	}
	if va.patch != vb.patch {
		return cmpIntVal(va.patch, vb.patch)
	}
	if len(va.pre) == 0 && len(vb.pre) == 0 {
		return 0
	}
	if len(va.pre) == 0 {
		return 1
	}
	if len(vb.pre) == 0 {
		return -1
	}
	n := min(len(va.pre), len(vb.pre))
	for i := 0; i < n; i++ {
		ai, aErr := strconv.Atoi(va.pre[i])
		bi, bErr := strconv.Atoi(vb.pre[i])
		switch {
		case aErr == nil && bErr == nil:
			if ai != bi {
				return cmpIntVal(ai, bi)
			}
		case aErr == nil && bErr != nil:
			return -1
		case aErr != nil && bErr == nil:
			return 1
		default:
			if c := strings.Compare(va.pre[i], vb.pre[i]); c != 0 {
				return c
			}
		}
	}
	return cmpIntVal(len(va.pre), len(vb.pre))
}

// IsNewerVersion reports whether latest is a valid SemVer strictly newer than
// a valid current SemVer.
func IsNewerVersion(current, latest string) bool {
	if !parseAgentSemver(current).valid || !parseAgentSemver(latest).valid {
		return false
	}
	return CompareSemver(current, latest) < 0
}

func cmpIntVal(a, b int) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

// DetectInstallMethod inspects binPath (and its symlink target when available)
// to infer which package manager or native installer owns the binary.
func DetectInstallMethod(binPath string) InstallMethod {
	paths := []string{binPath}
	if resolved, err := filepath.EvalSymlinks(binPath); err == nil && resolved != "" && resolved != binPath {
		paths = append(paths, resolved)
	}
	return classifyInstallPath(paths...)
}

func classifyInstallPath(paths ...string) InstallMethod {
	// Normalize slashes and lowercase so macOS, Linux, and Windows paths share
	// one deterministic classification table.
	var norm []string
	for _, p := range paths {
		s := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(p), `\`, "/"))
		if s != "" {
			norm = append(norm, s)
		}
	}
	hasAny := func(substrs ...string) bool {
		for _, p := range norm {
			for _, sub := range substrs {
				if strings.Contains(p, sub) {
					return true
				}
			}
		}
		return false
	}

	// Check specific package managers before generic node/npm directories
	// because yarn/pnpm/bun paths may also include "node_modules".
	switch {
	case hasAny("/caskroom/"):
		return InstallMethodHomebrewCask
	case hasAny("/cellar/", "/homebrew/", "/linuxbrew/"):
		return InstallMethodHomebrew
	case hasAny("/.bun/", "/bun/bin/"):
		return InstallMethodBun
	case hasAny("/pnpm/", "/.pnpm/", "/library/pnpm"):
		return InstallMethodPnpm
	case hasAny("/yarn/", "/.yarn/"):
		return InstallMethodYarn
	case hasAny("/node_modules/", "/.nvm/", "/.npm-global/", "/.npm-packages/", "/.npm/", "/.volta/", "/.fnm/", "/appdata/roaming/npm/", "/appdata/local/npm/", "/program files/nodejs/"):
		return InstallMethodNpm
	case hasAny("/.local/bin/", "/.local/share/claude/", "/.claude/", "/.opencode/", "/.mimocode/", "/.hermes/", "/.zcode/", "/.kimi-code/", "/.dsh/", "/zcode.app/", "/opt/zcode/", "/programs/zcode/", "/.antigravity/", "/antigravity.app/", "/opt/antigravity/", "/.codex/packages/standalone/", "/programs/claude/", "/programs/antigravity/", "/anthropicclaude/"):
		return InstallMethodNative
	default:
		return InstallMethodUnknown
	}
}

// ResolveUpdatePlan picks the safest update command for provider given its
// local binary path and detected InstallMethod.
func ResolveUpdatePlan(provider Provider, binPath string, method InstallMethod, lookPath func(string) (string, error)) (UpdatePlan, error) {
	return resolveUpdatePlanWithRegistry(DefaultRegistry(), provider, binPath, method, lookPath)
}

// findSiblingExecutable looks for an executable named pm in the same toolchain
// bin directory as binPath (for example, resolving ~/.nvm/.../bin/npm next to
// ~/.nvm/.../bin/claude instead of picking an unrelated /usr/local/bin/npm).
func findSiblingExecutable(binPath, pm string) string {
	binPath = strings.TrimSpace(binPath)
	pm = strings.TrimSpace(pm)
	if binPath == "" || pm == "" {
		return ""
	}
	var candidateDirs []string
	seen := make(map[string]bool)
	addDir := func(dir string) {
		dir = strings.TrimSpace(dir)
		if dir == "" || dir == "." {
			return
		}
		clean := filepath.Clean(dir)
		key := clean
		if runtime.GOOS == "windows" {
			key = strings.ToLower(clean)
		}
		if seen[key] {
			return
		}
		seen[key] = true
		candidateDirs = append(candidateDirs, clean)
	}

	addNodePrefixBin := func(p string) {
		norm := strings.ReplaceAll(p, `\`, "/")
		if idx := strings.Index(strings.ToLower(norm), "/lib/node_modules/"); idx > 0 {
			addDir(filepath.Join(filepath.FromSlash(norm[:idx]), "bin"))
		}
	}

	addDir(filepath.Dir(binPath))
	addNodePrefixBin(binPath)
	if resolved, err := filepath.EvalSymlinks(binPath); err == nil && resolved != "" {
		addDir(filepath.Dir(resolved))
		addNodePrefixBin(resolved)
	}

	for _, dir := range candidateDirs {
		if found := executableInDir(dir, pm); found != "" {
			return found
		}
	}
	return ""
}

func executableInDir(dir, name string) string {
	candidates := []string{name}
	if runtime.GOOS == "windows" {
		ext := strings.ToLower(filepath.Ext(name))
		if ext == "" {
			candidates = []string{name + ".exe", name + ".cmd", name + ".bat", name}
		}
	}
	for _, cand := range candidates {
		full := filepath.Join(dir, cand)
		info, err := os.Stat(full)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if runtime.GOOS != "windows" && info.Mode().Perm()&0111 == 0 {
			continue
		}
		return full
	}
	return ""
}

func setEnvKey(env []string, key, value string) []string {
	caseInsensitive := runtime.GOOS == "windows"
	matchKey := func(k string) bool {
		if caseInsensitive {
			return strings.EqualFold(k, key)
		}
		return k == key
	}
	out := make([]string, 0, len(env)+1)
	replaced := false
	for _, kv := range env {
		if k, _, ok := strings.Cut(kv, "="); ok && matchKey(k) {
			if !replaced {
				out = append(out, k+"="+value)
				replaced = true
			}
			continue
		}
		out = append(out, kv)
	}
	if !replaced {
		out = append(out, key+"="+value)
	}
	return out
}

func prependDirToEnvPATH(env []string, dir string) []string {
	dir = strings.TrimSpace(dir)
	if dir == "" || !filepath.IsAbs(dir) {
		return env
	}
	caseInsensitive := runtime.GOOS == "windows"
	pathKey := "PATH"
	current := ""
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && ((caseInsensitive && strings.EqualFold(k, "PATH")) || (!caseInsensitive && k == "PATH")) {
			pathKey = k
			current = v
		}
	}
	merged := mergePATHList(dir, current, nil, os.PathListSeparator, caseInsensitive)
	return setEnvKey(env, pathKey, merged)
}

// buildUpdateCommandEnv constructs the child environment for plan, applying
// non-interactive defaults, plan.Env overrides, and prepending plan.Command's
// directory to PATH so script shebangs (e.g. `#!/usr/bin/env node` inside nvm's
// npm) bind to the same runtime installation instead of a system /usr/local/bin.
func buildUpdateCommandEnv(baseEnv []string, plan UpdatePlan) []string {
	env := append([]string(nil), baseEnv...)
	env = setEnvKey(env, "CI", "1")
	env = setEnvKey(env, "NO_COLOR", "1")
	for _, kv := range plan.Env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			env = setEnvKey(env, k, v)
		}
	}
	if filepath.IsAbs(plan.Command) {
		env = prependDirToEnvPATH(env, filepath.Dir(plan.Command))
	}
	return env
}

// summarizeUpdateError extracts a clear, actionable failure summary from CLI
// updater logs, recognizing npm EACCES/EPERM errors and skipping noisy stack frames.
func summarizeUpdateError(lines []string, plan UpdatePlan) string {
	if len(lines) == 0 {
		return ""
	}
	var (
		hasPermErr bool
		permPath   string
		npmCode    string
		npmMsg     string
		filtered   []string
	)
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		low := strings.ToLower(line)
		if strings.Contains(low, "eacces") || strings.Contains(low, "eperm") || strings.Contains(low, "permission denied") {
			hasPermErr = true
		}
		if idx := strings.Index(low, "npm error path "); idx >= 0 {
			p := strings.TrimSpace(line[idx+len("npm error path "):])
			if p != "" {
				permPath = p
			}
		} else if idx := strings.Index(low, "npm err! path "); idx >= 0 {
			p := strings.TrimSpace(line[idx+len("npm err! path "):])
			if p != "" {
				permPath = p
			}
		}
		if npmCode == "" {
			if idx := strings.Index(low, "npm error code "); idx >= 0 {
				npmCode = strings.TrimSpace(line[idx+len("npm error code "):])
			} else if idx := strings.Index(low, "npm err! code "); idx >= 0 {
				npmCode = strings.TrimSpace(line[idx+len("npm err! code "):])
			}
		}
		// Normalize npm error/err! prefix once so arbitrary indentation before stack frames is handled.
		if strings.HasPrefix(low, "npm error") || strings.HasPrefix(low, "npm err!") {
			prefixLen := len("npm error")
			if strings.HasPrefix(low, "npm err!") {
				prefixLen = len("npm err!")
			}
			body := strings.TrimSpace(line[prefixLen:])
			bodyLow := strings.ToLower(body)
			if body == "" ||
				strings.HasPrefix(bodyLow, "at ") ||
				strings.Contains(bodyLow, "a complete log of this run") {
				continue
			}
			if npmMsg == "" &&
				!strings.HasPrefix(bodyLow, "code ") &&
				!strings.HasPrefix(bodyLow, "syscall ") &&
				!strings.HasPrefix(bodyLow, "errno ") &&
				!strings.HasPrefix(bodyLow, "path ") &&
				!strings.HasPrefix(bodyLow, "dest ") {
				npmMsg = body
			}
		} else if strings.HasPrefix(low, "npm notice") || strings.Contains(low, "a complete log of this run") {
			continue
		}
		filtered = append(filtered, line)
	}
	if hasPermErr {
		target := "global package directory"
		if permPath != "" {
			target = permPath
		}
		cmdHint := strings.TrimSpace(plan.DisplayCommand)
		if cmdHint != "" {
			return fmt.Sprintf("permission denied (EACCES) writing %s — run `%s` with elevated privileges in terminal or use a user-writable prefix (e.g. nvm)", target, cmdHint)
		}
		return fmt.Sprintf("permission denied (EACCES) writing %s — run the upgrade in terminal with elevated privileges or use a user-writable prefix (e.g. nvm)", target)
	}
	if npmCode != "" && npmMsg != "" {
		return fmt.Sprintf("npm %s: %s", npmCode, npmMsg)
	}
	if npmMsg != "" {
		return npmMsg
	}
	if len(filtered) > 0 {
		return summarizeStderr(filtered)
	}
	return summarizeStderr(lines)
}

func resolveUpdatePlanWithRegistry(reg *ProviderRegistry, provider Provider, binPath string, method InstallMethod, lookPath func(string) (string, error)) (UpdatePlan, error) {
	if lookPath == nil {
		lookPath = ResolveCLI
	}
	makePkgPlan := func(pm string, args ...string) (UpdatePlan, bool) {
		p := findSiblingExecutable(binPath, pm)
		if p == "" {
			var err error
			p, err = lookPath(pm)
			if err != nil || p == "" {
				return UpdatePlan{}, false
			}
		}
		return UpdatePlan{
			Provider:       provider,
			Method:         method,
			Command:        p,
			Args:           args,
			DisplayCommand: pm + " " + strings.Join(args, " "),
		}, true
	}

	switch provider {
	case ProviderClaude:
		switch method {
		case InstallMethodNpm:
			if plan, ok := makePkgPlan("npm", "install", "-g", "@anthropic-ai/claude-code@latest"); ok {
				return plan, nil
			}
		case InstallMethodPnpm:
			if plan, ok := makePkgPlan("pnpm", "add", "-g", "@anthropic-ai/claude-code@latest"); ok {
				return plan, nil
			}
		case InstallMethodBun:
			if plan, ok := makePkgPlan("bun", "add", "-g", "@anthropic-ai/claude-code@latest"); ok {
				return plan, nil
			}
		case InstallMethodYarn:
			if plan, ok := makePkgPlan("yarn", "global", "add", "@anthropic-ai/claude-code@latest"); ok {
				return plan, nil
			}
		case InstallMethodHomebrewCask:
			if plan, ok := makePkgPlan("brew", "upgrade", "--cask", "claude-code"); ok {
				return plan, nil
			}
		case InstallMethodHomebrew:
			if plan, ok := makePkgPlan("brew", "upgrade", "claude-code"); ok {
				return plan, nil
			}
		}
		if strings.TrimSpace(binPath) == "" {
			return UpdatePlan{}, errors.New("claude binary not found")
		}
		return UpdatePlan{
			Provider:       provider,
			Method:         InstallMethodNative,
			Command:        binPath,
			Args:           []string{"update"},
			DisplayCommand: "claude update",
		}, nil

	case ProviderCodex:
		switch method {
		case InstallMethodNative:
			if strings.TrimSpace(binPath) != "" {
				return UpdatePlan{
					Provider:       provider,
					Method:         InstallMethodNative,
					Command:        binPath,
					Args:           []string{"update"},
					DisplayCommand: "codex update",
				}, nil
			}
		case InstallMethodHomebrewCask:
			if plan, ok := makePkgPlan("brew", "upgrade", "--cask", "codex"); ok {
				return plan, nil
			}
		case InstallMethodHomebrew:
			if plan, ok := makePkgPlan("brew", "upgrade", "codex"); ok {
				return plan, nil
			}
		case InstallMethodPnpm:
			if plan, ok := makePkgPlan("pnpm", "add", "-g", "@openai/codex@latest"); ok {
				return plan, nil
			}
		case InstallMethodBun:
			if plan, ok := makePkgPlan("bun", "add", "-g", "@openai/codex@latest"); ok {
				return plan, nil
			}
		case InstallMethodYarn:
			if plan, ok := makePkgPlan("yarn", "global", "add", "@openai/codex@latest"); ok {
				return plan, nil
			}
		case InstallMethodNpm:
			if plan, ok := makePkgPlan("npm", "install", "-g", "@openai/codex@latest"); ok {
				return plan, nil
			}
		}
		// Modern Codex CLI ships a built-in `codex update` command; fall back to it
		// before failing when no external package manager is available.
		if strings.TrimSpace(binPath) != "" {
			return UpdatePlan{
				Provider:       provider,
				Method:         InstallMethodNative,
				Command:        binPath,
				Args:           []string{"update"},
				DisplayCommand: "codex update",
			}, nil
		}
		if plan, ok := makePkgPlan("npm", "install", "-g", "@openai/codex@latest"); ok {
			plan.Method = InstallMethodNpm
			return plan, nil
		}
		if plan, ok := makePkgPlan("brew", "upgrade", "--cask", "codex"); ok {
			plan.Method = InstallMethodHomebrewCask
			return plan, nil
		}
		return UpdatePlan{}, errors.New("no supported package manager (npm, pnpm, bun, yarn, or brew) found in PATH to update codex")

	case ProviderAntigravity:
		if strings.TrimSpace(binPath) == "" {
			return UpdatePlan{}, errors.New("agy binary not found")
		}
		return UpdatePlan{
			Provider:       provider,
			Method:         InstallMethodNative,
			Command:        binPath,
			Args:           []string{"update"},
			DisplayCommand: "agy update",
		}, nil

	default:
		if reg == nil {
			reg = DefaultRegistry()
		}
		if prov, ok := reg.Get(provider); ok && isExternalProvider(prov) {
			desc := prov.Descriptor()
			npmPkg := ""
			if desc.UpdateSpec != nil && strings.TrimSpace(desc.UpdateSpec.NPMPkg) != "" {
				npmPkg = strings.TrimSpace(desc.UpdateSpec.NPMPkg)
			} else if desc.InstallSpec != nil && strings.TrimSpace(desc.InstallSpec.NPMPkg) != "" {
				npmPkg = strings.TrimSpace(desc.InstallSpec.NPMPkg)
			}
			if npmPkg != "" {
				pkgLatest := npmPkg + "@latest"
				switch method {
				case InstallMethodPnpm:
					if plan, ok := makePkgPlan("pnpm", "add", "-g", pkgLatest); ok {
						return plan, nil
					}
				case InstallMethodBun:
					if plan, ok := makePkgPlan("bun", "add", "-g", pkgLatest); ok {
						return plan, nil
					}
				case InstallMethodYarn:
					if plan, ok := makePkgPlan("yarn", "global", "add", pkgLatest); ok {
						return plan, nil
					}
				case InstallMethodNpm:
					if plan, ok := makePkgPlan("npm", "install", "-g", pkgLatest); ok {
						return plan, nil
					}
				}
			}
			if desc.InstallSpec != nil {
				if method == InstallMethodHomebrewCask && desc.InstallSpec.BrewCask != "" {
					if plan, ok := makePkgPlan("brew", "upgrade", "--cask", desc.InstallSpec.BrewCask); ok {
						return plan, nil
					}
				}
				if method == InstallMethodHomebrew && desc.InstallSpec.BrewFormula != "" {
					if plan, ok := makePkgPlan("brew", "upgrade", desc.InstallSpec.BrewFormula); ok {
						return plan, nil
					}
				}
			}
			if strings.TrimSpace(binPath) != "" {
				name := reg.BinaryName(provider)
				cmdBin, cmdArgs := binPath, []string{"update"}
				if ap, isACP := prov.(*acpSpecProvider); isACP {
					if rb, ra, err := ap.resolveCommand(binPath, cmdArgs); err == nil {
						cmdBin, cmdArgs = rb, ra
					}
				}
				return UpdatePlan{
					Provider:       provider,
					Method:         method,
					Command:        cmdBin,
					Args:           cmdArgs,
					DisplayCommand: name + " update",
				}, nil
			}
			if npmPkg != "" {
				if plan, ok := makePkgPlan("npm", "install", "-g", npmPkg+"@latest"); ok {
					plan.Method = InstallMethodNpm
					return plan, nil
				}
			}
		}
		return UpdatePlan{}, fmt.Errorf("unsupported agent provider: %s", provider)
	}
}

// ProbeInstalledVersion executes `<binPath> --version` and extracts the SemVer.
func (u *CLIUpdater) ProbeInstalledVersion(ctx context.Context, provider Provider, binPath string) (string, error) {
	if u != nil && u.ProbeVersionFn != nil {
		return u.ProbeVersionFn(ctx, provider, binPath)
	}
	if strings.TrimSpace(binPath) == "" {
		return "", errors.New("empty CLI path")
	}
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	execBin := binPath
	execArgs := []string{"--version"}
	if prov, ok := u.registry().Get(provider); ok && isExternalProvider(prov) {
		if rec := prov.Descriptor().UpdateSpec; rec != nil && len(rec.VersionArgs) > 0 {
			execArgs = append([]string(nil), rec.VersionArgs...)
		}
		if ap, isACP := prov.(*acpSpecProvider); isACP {
			var err error
			execBin, execArgs, err = ap.resolveCommand(binPath, execArgs)
			if err != nil {
				return "", err
			}
		}
	}
	cmd := exec.CommandContext(probeCtx, execBin, execArgs...)
	cmd.Stdin = bytes.NewReader(nil)
	if filepath.IsAbs(execBin) {
		cmd.Env = prependDirToEnvPATH(os.Environ(), filepath.Dir(execBin))
	}
	process.HideConsoleWindow(cmd)
	out, err := cmd.CombinedOutput()
	ver := ExtractVersion(string(out))
	if ver != "" {
		return ver, nil
	}
	if err != nil {
		return "", fmt.Errorf("%s --version: %w", filepath.Base(binPath), err)
	}
	return "", fmt.Errorf("could not parse version from %q", strings.TrimSpace(string(out)))
}

// CheckLatestVersion queries the authoritative package registry or GitHub
// Releases API for the latest stable version of provider.
func (u *CLIUpdater) CheckLatestVersion(ctx context.Context, provider Provider, currentVersion string) (string, string, error) {
	switch provider {
	case ProviderClaude:
		if ver, err := u.fetchNPMLatest(ctx, "@anthropic-ai%2Fclaude-code"); err == nil && ver != "" {
			return ver, "https://github.com/anthropics/claude-code/blob/main/CHANGELOG.md", nil
		}
		ver, err := u.fetchPlainVersion(ctx, u.claudeGCSURL())
		if err != nil {
			return "", "", err
		}
		return ver, "https://github.com/anthropics/claude-code/blob/main/CHANGELOG.md", nil

	case ProviderCodex:
		if ver, err := u.fetchNPMLatest(ctx, "@openai%2Fcodex"); err == nil && ver != "" {
			return ver, "https://github.com/openai/codex/releases", nil
		}
		ver, url, err := u.fetchGitHubLatest(ctx, "openai/codex")
		if err != nil {
			return "", "", err
		}
		return ver, url, nil

	case ProviderAntigravity:
		return u.fetchGitHubLatest(ctx, "google-antigravity/antigravity-cli")

	default:
		if prov, ok := u.registry().Get(provider); ok && isExternalProvider(prov) {
			if rec := prov.Descriptor().UpdateSpec; rec != nil {
				if rec.GitHubRepo != "" {
					if ver, url, err := u.fetchGitHubLatest(ctx, rec.GitHubRepo); err == nil && ver != "" {
						if rec.ReleaseURL != "" {
							url = rec.ReleaseURL
						}
						return ver, url, nil
					}
				}
				if rec.NPMPkg != "" {
					escaped := strings.ReplaceAll(rec.NPMPkg, "/", "%2F")
					if ver, err := u.fetchNPMLatest(ctx, escaped); err == nil && ver != "" {
						rel := rec.ReleaseURL
						if rel == "" {
							rel = "https://www.npmjs.com/package/" + rec.NPMPkg
						}
						return ver, rel, nil
					}
				}
				if rec.LatestURL != "" {
					ver, err := u.fetchPlainVersion(ctx, rec.LatestURL)
					if err != nil {
						ver, err = u.fetchJSONVersion(ctx, rec.LatestURL, string(provider))
					}
					if err == nil && ver != "" {
						return ver, rec.ReleaseURL, nil
					}
					if err != nil {
						return "", rec.ReleaseURL, err
					}
				}
			}
		}
		return "", "", fmt.Errorf("unsupported provider %s", provider)
	}
}

func (u *CLIUpdater) fetchNPMLatest(ctx context.Context, escapedPkg string) (string, error) {
	return u.fetchJSONVersion(ctx, fmt.Sprintf("%s/%s/latest", u.npmBase(), escapedPkg), "npm registry")
}

func (u *CLIUpdater) fetchJSONVersion(ctx context.Context, url, source string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "MyCode-AgentUpdater")

	resp, err := u.httpClient().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%s returned HTTP %d", source, resp.StatusCode)
	}
	var payload struct {
		Version string `json:"version"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 512*1024)).Decode(&payload); err != nil {
		return "", err
	}
	ver := ExtractVersion(payload.Version)
	if ver == "" {
		return "", fmt.Errorf("invalid %s version %q", source, payload.Version)
	}
	return ver, nil
}

func (u *CLIUpdater) fetchGitHubLatest(ctx context.Context, repo string) (string, string, error) {
	url := fmt.Sprintf("%s/repos/%s/releases/latest", u.githubBase(), repo)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "MyCode-AgentUpdater")

	resp, err := u.httpClient().Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("GitHub releases returned HTTP %d", resp.StatusCode)
	}
	var payload struct {
		TagName string `json:"tag_name"`
		HTMLURL string `json:"html_url"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
		return "", "", err
	}
	ver := ExtractVersion(payload.TagName)
	if ver == "" {
		return "", "", fmt.Errorf("invalid release tag %q", payload.TagName)
	}
	relURL := strings.TrimSpace(payload.HTMLURL)
	if relURL == "" {
		relURL = "https://github.com/" + repo + "/releases"
	}
	return ver, relURL, nil
}

func (u *CLIUpdater) fetchPlainVersion(ctx context.Context, url string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "MyCode-AgentUpdater")
	resp, err := u.httpClient().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("version check returned HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return "", err
	}
	if _, suffix, ok := strings.Cut(string(raw), "https://downloads.cursor.com/lab/"); ok {
		version, _, _ := strings.Cut(suffix, "/")
		raw = []byte(version)
	}
	ver := ExtractVersion(string(raw))
	if ver == "" {
		return "", fmt.Errorf("unrecognized version %q", strings.TrimSpace(string(raw)))
	}
	return ver, nil
}

// CheckProvider probes the local binary version, detects its install method,
// resolves its update plan, and queries upstream for a newer release.
func (u *CLIUpdater) CheckProvider(ctx context.Context, status CLIStatus) AgentUpdateInfo {
	info := AgentUpdateInfo{
		Provider:   status.Provider,
		Installed:  status.Installed,
		BinaryPath: status.Path,
	}
	if !status.Installed || status.InWSL() || strings.TrimSpace(status.Path) == "" {
		return info
	}

	info.InstallMethod = DetectInstallMethod(status.Path)
	if plan, err := resolveUpdatePlanWithRegistry(u.registry(), status.Provider, status.Path, info.InstallMethod, u.lookPath()); err == nil {
		info.UpdatePlan = plan
	} else {
		info.PlanError = err.Error()
	}

	curVer, curErr := u.ProbeInstalledVersion(ctx, status.Provider, status.Path)
	if curErr == nil {
		info.CurrentVersion = curVer
	}

	latestVer, relURL, latestErr := u.CheckLatestVersion(ctx, status.Provider, curVer)
	if latestErr != nil {
		info.CheckError = latestErr.Error()
		return info
	}
	info.LatestVersion = latestVer
	info.ReleaseURL = relURL
	if curErr != nil && curVer == "" {
		info.CheckError = curErr.Error()
		return info
	}
	info.UpdateAvailable = IsNewerVersion(curVer, latestVer)
	return info
}

// RunUpdate executes plan in an isolated process group and streams cleaned
// stdout/stderr lines to onLog. Canceling ctx terminates the entire subtree.
func (u *CLIUpdater) RunUpdate(ctx context.Context, plan UpdatePlan, onLog func(line string)) error {
	if u != nil && u.RunUpdateFn != nil {
		return u.RunUpdateFn(ctx, plan, onLog)
	}
	if strings.TrimSpace(plan.Command) == "" {
		return errors.New("update command is empty")
	}

	cmd := newAgentProcess(exec.Command(plan.Command, plan.Args...))
	cmd.Stdin = bytes.NewReader(nil)
	cmd.Env = buildUpdateCommandEnv(os.Environ(), plan)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}

	if err := cmd.Start(); err != nil {
		return err
	}

	var (
		killMu    sync.Mutex
		reaping   bool
		pipesDone = make(chan struct{})
		killOnce  sync.Once
	)
	killSafe := func() {
		killMu.Lock()
		defer killMu.Unlock()
		if !reaping {
			_ = cmd.kill()
		}
	}
	killAll := func() {
		killOnce.Do(func() {
			killSafe()
			// Retry process-group SIGKILL until stdout/stderr pipes close so a
			// child that was mid-fork during the initial killpg (notably on
			// macOS/XNU) cannot survive holding the pipes open. Guarded by
			// killMu so no signal is sent once cmd.Wait() begins reaping the PID.
			go func() {
				ticker := time.NewTicker(50 * time.Millisecond)
				defer ticker.Stop()
				for {
					select {
					case <-pipesDone:
						return
					case <-ticker.C:
						killSafe()
					}
				}
			}()
		})
	}
	stopWatch := context.AfterFunc(ctx, killAll)
	defer stopWatch()

	var (
		wg          sync.WaitGroup
		logMu       sync.Mutex
		tailLines   []string
		emitCleaned = func(raw string) {
			// Handle \r progress rewrites by keeping the final non-empty segment.
			if idx := strings.LastIndexByte(raw, '\r'); idx >= 0 {
				raw = raw[idx+1:]
			}
			line := strings.TrimSpace(stripANSI(raw))
			if line == "" {
				return
			}
			logMu.Lock()
			if len(tailLines) >= 60 {
				tailLines = append(tailLines[1:], line)
			} else {
				tailLines = append(tailLines, line)
			}
			logMu.Unlock()
			if onLog != nil {
				onLog(line)
			}
		}
	)

	wg.Add(2)
	go func() {
		defer wg.Done()
		scanLines(stdout, emitCleaned, func(error) {})
	}()
	go func() {
		defer wg.Done()
		scanLines(stderr, emitCleaned, func(error) {})
	}()

	wg.Wait()
	close(pipesDone)
	killMu.Lock()
	reaping = true
	killMu.Unlock()
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if waitErr != nil {
		logMu.Lock()
		summary := summarizeUpdateError(tailLines, plan)
		logMu.Unlock()
		if summary != "" {
			return fmt.Errorf("%s (%w)", summary, waitErr)
		}
		return waitErr
	}
	return nil
}

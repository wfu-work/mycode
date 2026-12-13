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
	cursorInstallerURL     = "https://cursor.com/install"
	grokLatestURL          = "https://x.ai/cli/unified/latest"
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
	HTTPClient     *http.Client
	NPMRegistry    string
	GitHubAPIBase  string
	ClaudeLatest   string
	LookPath       func(string) (string, error)
	ProbeVersionFn func(ctx context.Context, provider Provider, binPath string) (string, error)
	RunUpdateFn    func(ctx context.Context, plan UpdatePlan, onLog func(string)) error
	DetectCLIsFn   func() map[Provider]CLIStatus
	ProbeAuthFn    func(Provider) AuthStatus
}

// NewCLIUpdater constructs a production CLIUpdater with sensible timeouts.
func NewCLIUpdater() *CLIUpdater {
	return &CLIUpdater{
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
	if u != nil && u.HTTPClient != nil {
		return u.HTTPClient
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
	if lookPath == nil {
		lookPath = ResolveCLI
	}
	makePkgPlan := func(pm string, args ...string) (UpdatePlan, bool) {
		p, err := lookPath(pm)
		if err != nil || p == "" {
			return UpdatePlan{}, false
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

	case ProviderOpenCode, ProviderMiMoCode:
		bin := BinaryName(provider)
		if strings.TrimSpace(binPath) == "" {
			return UpdatePlan{}, fmt.Errorf("%s binary not found", bin)
		}
		return UpdatePlan{
			Provider:       provider,
			Method:         method,
			Command:        binPath,
			Args:           []string{"upgrade"},
			DisplayCommand: bin + " upgrade",
		}, nil

	case ProviderHermes, ProviderGrok, ProviderCursor, ProviderKiro:
		bin := BinaryName(provider)
		if strings.TrimSpace(binPath) == "" {
			return UpdatePlan{}, fmt.Errorf("%s binary not found", bin)
		}
		return UpdatePlan{
			Provider:       provider,
			Method:         InstallMethodNative,
			Command:        binPath,
			Args:           []string{"update"},
			DisplayCommand: bin + " update",
		}, nil

	case ProviderZCode:
		pkg := "zcode-app-cli@latest"
		resolvedBin := binPath
		if r, err := filepath.EvalSymlinks(binPath); err == nil && r != "" {
			resolvedBin = r
		}
		if strings.Contains(strings.ToLower(strings.ReplaceAll(resolvedBin, `\`, "/")), "@zhipu/zcode") {
			pkg = "@zhipu/zcode@latest"
		}
		switch method {
		case InstallMethodHomebrewCask:
			if plan, ok := makePkgPlan("brew", "upgrade", "--cask", "zcode"); ok {
				return plan, nil
			}
		case InstallMethodHomebrew:
			if plan, ok := makePkgPlan("brew", "upgrade", "zcode"); ok {
				return plan, nil
			}
		case InstallMethodPnpm:
			if plan, ok := makePkgPlan("pnpm", "add", "-g", pkg); ok {
				return plan, nil
			}
		case InstallMethodBun:
			if plan, ok := makePkgPlan("bun", "add", "-g", pkg); ok {
				return plan, nil
			}
		case InstallMethodYarn:
			if plan, ok := makePkgPlan("yarn", "global", "add", pkg); ok {
				return plan, nil
			}
		case InstallMethodNpm:
			if plan, ok := makePkgPlan("npm", "install", "-g", pkg); ok {
				return plan, nil
			}
		}
		if plan, ok := makePkgPlan("npm", "install", "-g", pkg); ok {
			plan.Method = InstallMethodNpm
			return plan, nil
		}
		if plan, ok := makePkgPlan("brew", "upgrade", "--cask", "zcode"); ok {
			plan.Method = InstallMethodHomebrewCask
			return plan, nil
		}
		return UpdatePlan{}, errors.New("no supported package manager (npm, pnpm, bun, yarn, or brew) found in PATH to update zcode")

	case ProviderPi:
		if strings.TrimSpace(binPath) == "" {
			return UpdatePlan{}, errors.New("pi binary not found")
		}
		bin, args, err := piCommand(binPath, []string{"update", "--self"})
		if err != nil {
			return UpdatePlan{}, err
		}
		return UpdatePlan{Provider: provider, Method: method, Command: bin, Args: args, DisplayCommand: "pi update --self"}, nil

	case ProviderOhMyPi, ProviderCodeBuddy, ProviderCopilot, ProviderQwen, ProviderCline:
		name := BinaryName(provider)
		if strings.TrimSpace(binPath) == "" {
			return UpdatePlan{}, fmt.Errorf("%s binary not found", name)
		}
		bin, args, err := acpCLICommand(provider, binPath, []string{"update"})
		if err != nil {
			return UpdatePlan{}, err
		}
		return UpdatePlan{Provider: provider, Method: method, Command: bin, Args: args, DisplayCommand: name + " update"}, nil

	case ProviderKimi:
		switch method {
		case InstallMethodNpm:
			if plan, ok := makePkgPlan("npm", "install", "-g", "@moonshot-ai/kimi-code@latest"); ok {
				return plan, nil
			}
		case InstallMethodPnpm:
			if plan, ok := makePkgPlan("pnpm", "add", "-g", "@moonshot-ai/kimi-code@latest"); ok {
				return plan, nil
			}
		case InstallMethodBun:
			if plan, ok := makePkgPlan("bun", "add", "-g", "@moonshot-ai/kimi-code@latest"); ok {
				return plan, nil
			}
		case InstallMethodYarn:
			if plan, ok := makePkgPlan("yarn", "global", "add", "@moonshot-ai/kimi-code@latest"); ok {
				return plan, nil
			}
		case InstallMethodHomebrewCask:
			if plan, ok := makePkgPlan("brew", "upgrade", "--cask", "kimi-code"); ok {
				return plan, nil
			}
		case InstallMethodHomebrew:
			if plan, ok := makePkgPlan("brew", "upgrade", "kimi-code"); ok {
				return plan, nil
			}
		}
		if strings.TrimSpace(binPath) == "" {
			return UpdatePlan{}, errors.New("kimi binary not found")
		}
		return UpdatePlan{
			Provider:       provider,
			Method:         InstallMethodNative,
			Command:        binPath,
			Args:           []string{"upgrade"},
			DisplayCommand: "kimi upgrade",
		}, nil

	case ProviderDSH:
		pkg := "@deepseek-ai/dsh@latest"
		switch method {
		case InstallMethodPnpm:
			if plan, ok := makePkgPlan("pnpm", "add", "-g", pkg); ok {
				return plan, nil
			}
		case InstallMethodBun:
			if plan, ok := makePkgPlan("bun", "add", "-g", pkg); ok {
				return plan, nil
			}
		case InstallMethodYarn:
			if plan, ok := makePkgPlan("yarn", "global", "add", pkg); ok {
				return plan, nil
			}
		case InstallMethodNpm:
			if plan, ok := makePkgPlan("npm", "install", "-g", pkg); ok {
				return plan, nil
			}
		}
		for _, fallback := range []struct {
			pm     string
			method InstallMethod
			args   []string
		}{
			{"npm", InstallMethodNpm, []string{"install", "-g", pkg}},
			{"pnpm", InstallMethodPnpm, []string{"add", "-g", pkg}},
			{"bun", InstallMethodBun, []string{"add", "-g", pkg}},
			{"yarn", InstallMethodYarn, []string{"global", "add", pkg}},
		} {
			if plan, ok := makePkgPlan(fallback.pm, fallback.args...); ok {
				plan.Method = fallback.method
				return plan, nil
			}
		}
		return UpdatePlan{}, errors.New("no supported package manager (npm, pnpm, bun, or yarn) found in PATH to update dsh")

	case ProviderDroid:
		pkg := "droid@latest"
		switch method {
		case InstallMethodNpm:
			if plan, ok := makePkgPlan("npm", "install", "-g", pkg); ok {
				return plan, nil
			}
		case InstallMethodPnpm:
			if plan, ok := makePkgPlan("pnpm", "add", "-g", pkg); ok {
				return plan, nil
			}
		case InstallMethodBun:
			if plan, ok := makePkgPlan("bun", "add", "-g", pkg); ok {
				return plan, nil
			}
		case InstallMethodYarn:
			if plan, ok := makePkgPlan("yarn", "global", "add", pkg); ok {
				return plan, nil
			}
		}
		if strings.TrimSpace(binPath) == "" {
			return UpdatePlan{}, errors.New("droid binary not found")
		}
		return UpdatePlan{
			Provider:       provider,
			Method:         InstallMethodNative,
			Command:        binPath,
			Args:           []string{"update"},
			DisplayCommand: "droid update",
		}, nil

	default:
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
	var err error
	switch provider {
	case ProviderZCode:
		execBin, execArgs, err = resolveZCodeExec(binPath, execArgs)
	case ProviderPi:
		execBin, execArgs, err = piCommand(binPath, execArgs)
	case ProviderOhMyPi, ProviderCodeBuddy, ProviderCopilot, ProviderQwen, ProviderCline:
		execBin, execArgs, err = acpCLICommand(provider, binPath, execArgs)
	}
	if err != nil {
		return "", err
	}
	cmd := exec.CommandContext(probeCtx, execBin, execArgs...)
	cmd.Stdin = bytes.NewReader(nil)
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

	case ProviderOpenCode:
		if ver, url, err := u.fetchGitHubLatest(ctx, "anomalyco/opencode"); err == nil && ver != "" {
			return ver, url, nil
		}
		pkg := "opencode-ai"
		if parseAgentSemver(currentVersion).major >= 2 {
			pkg = "@opencode%2Fcli"
		}
		ver, err := u.fetchNPMLatest(ctx, pkg)
		if err != nil {
			return "", "", err
		}
		return ver, "https://github.com/anomalyco/opencode/releases", nil

	case ProviderHermes:
		return u.fetchGitHubLatest(ctx, "NousResearch/hermes-agent")
	case ProviderMiMoCode:
		return u.fetchGitHubLatest(ctx, "XiaomiMiMo/MiMo-Code")
	case ProviderCursor:
		// The legacy installer pins its build in the download URL. Read it as
		// text only. Updates run through the installed CLI on its own channel.
		ver, err := u.fetchPlainVersion(ctx, cursorInstallerURL)
		return ver, "https://docs.grok.com/build/whats-new", err
	case ProviderGrok:
		ver, err := u.fetchPlainVersion(ctx, grokLatestURL)
		if err != nil {
			return "", "", err
		}
		return ver, "https://grok.com/product/build/changelog", nil

	case ProviderZCode:
		if ver, url, err := u.fetchGitHubLatest(ctx, "zai-org/ZCode"); err == nil && ver != "" {
			return ver, url, nil
		}
		ver, err := u.fetchNPMLatest(ctx, "zcode-app-cli")
		if err != nil {
			return "", "", err
		}
		return ver, "https://github.com/zai-org/ZCode/releases", nil

	case ProviderPi:
		ver, err := u.fetchNPMLatest(ctx, "@earendil-works%2Fpi-coding-agent")
		return ver, "https://github.com/earendil-works/pi/releases", err

	case ProviderOhMyPi:
		ver, err := u.fetchNPMLatest(ctx, strings.ReplaceAll(ohMyPiPackage, "/", "%2F"))
		return ver, "https://github.com/can1357/oh-my-pi/releases", err

	case ProviderCodeBuddy, ProviderCopilot, ProviderQwen, ProviderCline:
		pkg := map[Provider]string{ProviderCodeBuddy: codeBuddyPackage, ProviderCopilot: copilotPackage, ProviderQwen: qwenPackage, ProviderCline: clinePackage}[provider]
		ver, err := u.fetchNPMLatest(ctx, strings.ReplaceAll(pkg, "/", "%2F"))
		return ver, "https://www.npmjs.com/package/" + pkg, err
	case ProviderKiro:
		ver, err := u.fetchJSONVersion(ctx, "https://desktop-release.q.us-east-1.amazonaws.com/latest/manifest.json", "Kiro")
		return ver, "https://kiro.dev/docs/cli/", err

	case ProviderKimi:
		ver, err := u.fetchNPMLatest(ctx, "@moonshot-ai%2Fkimi-code")
		if err != nil {
			return "", "", err
		}
		return ver, "https://www.npmjs.com/package/@moonshot-ai/kimi-code", nil

	case ProviderDSH:
		if ver, err := u.fetchNPMLatest(ctx, "@deepseek-ai%2Fdsh"); err == nil && ver != "" {
			return ver, "https://github.com/deepseek-ai/deepseek-harness/releases", nil
		}
		return u.fetchGitHubLatest(ctx, "deepseek-ai/deepseek-harness")

	case ProviderDroid:
		ver, err := u.fetchNPMLatest(ctx, "droid")
		if err != nil {
			return "", "", err
		}
		return ver, "https://docs.factory.ai/changelog/cli-updates", nil

	default:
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
	if url == cursorInstallerURL {
		_, suffix, ok := strings.Cut(string(raw), "https://downloads.cursor.com/lab/")
		if !ok {
			return "", errors.New("missing Cursor CLI release URL")
		}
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
	if plan, err := ResolveUpdatePlan(status.Provider, status.Path, info.InstallMethod, u.lookPath()); err == nil {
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
	cmd.Env = append(os.Environ(), "CI=1", "NO_COLOR=1")
	if len(plan.Env) > 0 {
		cmd.Env = append(cmd.Env, plan.Env...)
	}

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
			if len(tailLines) >= 20 {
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
		summary := summarizeStderr(tailLines)
		logMu.Unlock()
		if summary != "" {
			return fmt.Errorf("%s (%w)", summary, waitErr)
		}
		return waitErr
	}
	return nil
}

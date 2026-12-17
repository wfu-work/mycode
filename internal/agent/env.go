package agent

import (
	"bytes"
	"context"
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

const (
	pathMarkerBegin = "__MYCODE_PATH_BEGIN__"
	pathMarkerEnd   = "__MYCODE_PATH_END__"

	windowsCodexStandaloneBin = `packages\standalone\current\bin`
)

func (req RunRequest) environ() []string {
	if req.Environment == nil {
		return os.Environ()
	}
	return append([]string{}, req.Environment...)
}

func (req RunRequest) getenv(name string) string {
	if req.Environment == nil {
		return os.Getenv(name)
	}
	for i := len(req.Environment) - 1; i >= 0; i-- {
		if key, value, ok := strings.Cut(req.Environment[i], "="); ok && key == name {
			return value
		}
	}
	return ""
}

func (req RunRequest) resolveCLI(name string) (string, error) {
	if req.Environment == nil {
		return ResolveCLI(name)
	}
	path := req.getenv("PATH")
	lookPath := func(name string) (string, error) {
		for _, dir := range filepath.SplitList(path) {
			if !filepath.IsAbs(dir) {
				continue
			}
			executable := filepath.Join(dir, name)
			if info, err := os.Stat(executable); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 {
				return executable, nil
			}
		}
		return "", exec.ErrNotFound
	}
	return resolveCLI(name, lookPath, path)
}

var (
	shellPATHMu          sync.Mutex
	shellPATHCachedShell string
	shellPATHCachedValue string
	shellPATHCachedAt    time.Time
)

const shellPATHProbeCacheTTL = 5 * time.Second

func probeLoginShellPATHCached() string {
	shell := strings.TrimSpace(os.Getenv("SHELL"))
	if shellPATHCachedValue != "" && shellPATHCachedShell == shell && time.Since(shellPATHCachedAt) < shellPATHProbeCacheTTL {
		return shellPATHCachedValue
	}
	probed := probeLoginShellPATH()
	if probed != "" {
		shellPATHCachedShell = shell
		shellPATHCachedValue = probed
		shellPATHCachedAt = time.Now()
	}
	return probed
}

// HydrateCommonPATH enriches PATH with well-known local CLI directories
// without spawning a login shell subprocess. Suitable for the synchronous
// pre-window startup critical path.
func HydrateCommonPATH() {
	shellPATHMu.Lock()
	defer shellPATHMu.Unlock()
	home, _ := os.UserHomeDir()
	if runtime.GOOS == "windows" {
		if pathext := mergeWindowsPATHEXT(os.Getenv("PATHEXT")); pathext != "" && pathext != os.Getenv("PATHEXT") {
			_ = os.Setenv("PATHEXT", pathext)
		}
		merged := mergePATHList(
			"",
			os.Getenv("PATH"),
			commonWindowsCLIDirs(home, os.Getenv),
			os.PathListSeparator,
			true,
		)
		if merged != "" && merged != os.Getenv("PATH") {
			_ = os.Setenv("PATH", merged)
		}
		return
	}
	merged := mergePATH("", os.Getenv("PATH"), commonCLIDirs(home))
	if merged != "" && merged != os.Getenv("PATH") {
		_ = os.Setenv("PATH", merged)
	}
}

// HydrateShellPATH enriches the current process PATH with the user's shell /
// registry PATH plus common CLI installation directories on macOS, Linux, and
// Windows.
//
// GUI apps launched from Finder/Spotlight on macOS inherit only launchd's
// minimal `/usr/bin:/bin:/usr/sbin:/sbin`, while Explorer-launched apps on
// Windows can inherit a stale PATH or miss user-level npm/pnpm/scoop/local
// shims unless we hydrate PATH (and PATHEXT on Windows) at startup.
func HydrateShellPATH() {
	shellPATHMu.Lock()
	defer shellPATHMu.Unlock()
	home, _ := os.UserHomeDir()
	if runtime.GOOS == "windows" {
		if pathext := mergeWindowsPATHEXT(os.Getenv("PATHEXT")); pathext != "" && pathext != os.Getenv("PATHEXT") {
			_ = os.Setenv("PATHEXT", pathext)
		}
		merged := mergePATHList(
			probeWindowsPATH(),
			os.Getenv("PATH"),
			commonWindowsCLIDirs(home, os.Getenv),
			os.PathListSeparator,
			true,
		)
		if merged != "" && merged != os.Getenv("PATH") {
			_ = os.Setenv("PATH", merged)
		}
		return
	}
	merged := hydratePATHWithProbe(home, probeLoginShellPATHCached)
	if merged != "" && merged != os.Getenv("PATH") {
		_ = os.Setenv("PATH", merged)
	}
}

func hydratePATHWithProbe(home string, probe func() string) string {
	var shellPATH string
	if probe != nil {
		shellPATH = probe()
	}
	return mergePATH(shellPATH, os.Getenv("PATH"), commonCLIDirs(home))
}

func commonCLIDirs(home string) []string {
	var dirs []string
	if home != "" {
		dirs = append(dirs,
			filepath.Join(home, ".local", "bin"),
			filepath.Join(home, ".pi", "agent", "bin"),
			filepath.Join(home, ".local", "share", "pi-node", "current", "bin"),
			filepath.Join(home, ".grok", "bin"),
			filepath.Join(home, ".kimi-code", "bin"),
			filepath.Join(home, ".dsh", "bin"),
			filepath.Join(home, ".factory", "bin"),
			filepath.Join(home, ".hermes", "bin"),
			filepath.Join(home, ".opencode", "bin"),
			filepath.Join(home, ".mimocode", "bin"),
			filepath.Join(home, ".zcode", "bin"),
			filepath.Join(home, ".antigravity", "antigravity", "bin"),
			filepath.Join(home, ".antigravity", "bin"),
			filepath.Join(home, ".gemini", "antigravity", "bin"),
			filepath.Join(home, ".gemini", "antigravity-cli", "bin"),
			filepath.Join(home, ".cursor", "bin"),
			filepath.Join(home, ".codex", "packages", "standalone", "current", "bin"),
			filepath.Join(home, "bin"),
			filepath.Join(home, ".volta", "bin"),
			filepath.Join(home, ".bun", "bin"),
			filepath.Join(home, ".npm-global", "bin"),
			filepath.Join(home, ".npm-packages", "bin"),
			filepath.Join(home, ".npm", "bin"),
			filepath.Join(home, ".yarn", "bin"),
			filepath.Join(home, ".config", "yarn", "global", "node_modules", ".bin"),
			filepath.Join(home, "Library", "pnpm"),
			filepath.Join(home, ".local", "share", "pnpm"),
			filepath.Join(home, ".local", "share", "fnm", "aliases", "default", "bin"),
			filepath.Join(home, ".nvm", "current", "bin"),
			filepath.Join(home, ".nix-profile", "bin"),
			filepath.Join(home, ".cargo", "bin"),
			filepath.Join(home, "go", "bin"),
			filepath.Join(home, ".asdf", "shims"),
			filepath.Join(home, ".mise", "shims"),
			filepath.Join(home, ".local", "share", "mise", "shims"),
		)
		dirs = append(dirs, nvmNodeBinDirs(home)...)
	}
	dirs = append(dirs,
		"/opt/homebrew/bin",
		"/opt/homebrew/sbin",
		"/home/linuxbrew/.linuxbrew/bin",
		"/home/linuxbrew/.linuxbrew/sbin",
		"/usr/local/bin",
		"/usr/local/sbin",
		"/snap/bin",
		"/nix/var/nix/profiles/default/bin",
	)
	if runtime.GOOS == "darwin" {
		if home != "" {
			dirs = append(dirs,
				filepath.Join(home, "Applications", "Antigravity.app", "Contents", "Resources", "app", "bin"),
				filepath.Join(home, "Applications", "Cursor.app", "Contents", "Resources", "app", "bin"),
			)
		}
		dirs = append(dirs,
			"/Applications/Antigravity.app/Contents/Resources/app/bin",
			"/Applications/Cursor.app/Contents/Resources/app/bin",
			"/Applications/ZCode.app/Contents/Resources/glm",
		)
	} else if runtime.GOOS == "linux" {
		dirs = append(dirs,
			"/opt/antigravity/bin",
			"/opt/antigravity/resources/app/bin",
			"/opt/ZCode/resources/glm",
		)
	}
	return dirs
}

// nvmNodeBinDirs discovers installed ~/.nvm/versions/node/<ver>/bin folders
// newest-first so npm-installed CLIs (claude, codex) are still detected when a
// GUI launcher on Linux/macOS doesn't run nvm's shell init hook.
func nvmNodeBinDirs(home string) []string {
	root := filepath.Join(home, ".nvm", "versions", "node")
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) == 0 {
		return nil
	}
	names := make([]string, 0, len(entries))
	for _, ent := range entries {
		if ent.IsDir() {
			names = append(names, ent.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	out := make([]string, 0, len(names))
	for _, name := range names {
		out = append(out, filepath.Join(root, name, "bin"))
	}
	return out
}

func commonWindowsCLIDirs(home string, getenv func(string) string) []string {
	var dirs []string
	addJoin := func(base string, elems ...string) {
		base = strings.TrimSpace(base)
		if base == "" {
			return
		}
		parts := append([]string{base}, elems...)
		dirs = append(dirs, strings.Join(parts, `\`))
	}
	addPnpmDirs := func(base string, elems ...string) {
		// pnpm 11 moved global shims into bin. Older installs use the home directory directly.
		addJoin(base, append(elems, "bin")...)
		addJoin(base, elems...)
	}
	if home != "" {
		addJoin(home, ".local", "bin")
		addJoin(home, ".pi", "agent", "bin")
		addJoin(home, ".grok", "bin")
		addJoin(home, ".kimi-code", "bin")
		addJoin(home, ".dsh", "bin")
		addJoin(home, ".factory", "bin")
		addJoin(home, ".hermes", "bin")
		addJoin(home, ".opencode", "bin")
		addJoin(home, ".mimocode", "bin")
		addJoin(home, ".zcode", "bin")
		addJoin(home, ".antigravity", "antigravity", "bin")
		addJoin(home, ".antigravity", "bin")
		addJoin(home, ".gemini", "antigravity", "bin")
		addJoin(home, ".gemini", "antigravity-cli", "bin")
		addJoin(home, ".cursor", "bin")
		addJoin(home, ".codex", windowsCodexStandaloneBin)
		addJoin(home, "bin")
		addJoin(home, ".bun", "bin")
		addJoin(home, ".volta", "bin")
		addPnpmDirs(home, ".pnpm")
		addJoin(home, "scoop", "shims")
		addJoin(home, ".cargo", "bin")
		addJoin(home, "go", "bin")
		addJoin(home, ".mise", "shims")
	}
	if getenv != nil {
		if pnpmHome := strings.TrimSpace(getenv("PNPM_HOME")); filepath.IsAbs(pnpmHome) {
			addPnpmDirs(pnpmHome)
		}
		if xdgDataHome := strings.TrimSpace(getenv("XDG_DATA_HOME")); filepath.IsAbs(xdgDataHome) {
			addPnpmDirs(xdgDataHome, "pnpm")
		}
		if appData := getenv("APPDATA"); appData != "" {
			addJoin(appData, "npm")
			addPnpmDirs(appData, "pnpm")
		}
		if localAppData := getenv("LOCALAPPDATA"); localAppData != "" {
			addJoin(localAppData, "pi-node", "current")
			addJoin(localAppData, "omp")
			addJoin(localAppData, "npm")
			addPnpmDirs(localAppData, "pnpm")
			addJoin(localAppData, "Microsoft", "WinGet", "Links")
			addJoin(localAppData, "Yarn", "bin")
			addJoin(localAppData, "Volta", "bin")
			addJoin(localAppData, "Programs", "Antigravity", "bin")
			addJoin(localAppData, "Programs", "Antigravity", "resources", "app", "bin")
			addJoin(localAppData, "Antigravity", "bin")
			addJoin(localAppData, "Programs", "Cursor", "resources", "app", "bin")
			addJoin(localAppData, "Programs", "cursor", "resources", "app", "bin")
			addJoin(localAppData, "agy", "bin")
			addJoin(localAppData, "Programs", "OpenAI", "Codex", "bin")
			addJoin(localAppData, "Programs", "claude")
			addJoin(localAppData, "AnthropicClaude")
			addJoin(localAppData, "cursor-agent")
			addJoin(localAppData, "kiro", "bin")
			addJoin(localAppData, "hermes", "bin")
			addJoin(localAppData, "kimi-code", "bin")
			addJoin(localAppData, "factory", "bin")
			addJoin(localAppData, "Programs", "ZCode", "bin")
			addJoin(localAppData, "Programs", "ZCode", "resources", "glm")
		}
		if nvmSymlink := strings.TrimSpace(getenv("NVM_SYMLINK")); nvmSymlink != "" {
			dirs = append(dirs, nvmSymlink)
		}
		if nvmHome := strings.TrimSpace(getenv("NVM_HOME")); nvmHome != "" {
			dirs = append(dirs, nvmHome)
		}
		if progData := getenv("ProgramData"); progData != "" {
			addJoin(progData, "chocolatey", "bin")
		}
		if progFiles := getenv("ProgramFiles"); progFiles != "" {
			addJoin(progFiles, "nodejs")
			addJoin(progFiles, "Git", "cmd")
			addJoin(progFiles, "Git", "usr", "bin")
			addJoin(progFiles, "WinGet", "Links")
		}
		addJoin(getenv("ProgramFiles(x86)"), "WinGet", "Links")
	}
	return dirs
}

func windowsCodexPath() string {
	codexHome := strings.TrimSpace(os.Getenv("CODEX_HOME"))
	if codexHome == "" {
		if home, err := os.UserHomeDir(); err == nil {
			codexHome = filepath.Join(home, ".codex")
		}
	}
	localAppData := strings.TrimSpace(os.Getenv("LOCALAPPDATA"))
	for _, dir := range []string{
		strings.TrimSpace(os.Getenv("CODEX_INSTALL_DIR")),
		filepath.Join(codexHome, windowsCodexStandaloneBin),
		filepath.Join(localAppData, "Programs", "OpenAI", "Codex", "bin"),
	} {
		if !filepath.IsAbs(dir) {
			continue
		}
		path := filepath.Join(dir, "codex.exe")
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			return path
		}
	}
	return windowsCodexDesktopPath(filepath.Join(localAppData, "OpenAI", "Codex", "bin"))
}

func windowsCodexDesktopPath(binDir string) string {
	if !filepath.IsAbs(binDir) {
		return ""
	}
	dirs := []string{binDir}
	entries, _ := os.ReadDir(binDir)
	for _, entry := range entries {
		// Desktop retains previous runtimes by hash and stages updates in dot directories.
		if entry.IsDir() && !strings.HasPrefix(entry.Name(), ".") {
			dirs = append(dirs, filepath.Join(binDir, entry.Name()))
		}
	}
	var newestPath string
	var newestTime time.Time
	for _, dir := range dirs {
		path := filepath.Join(dir, "codex.exe")
		info, err := os.Stat(path)
		if err == nil && info.Mode().IsRegular() && info.ModTime().After(newestTime) {
			newestPath, newestTime = path, info.ModTime()
		}
	}
	return newestPath
}

func mergeWindowsPATHEXT(current string) string {
	required := []string{".COM", ".EXE", ".BAT", ".CMD"}
	seen := make(map[string]bool)
	var out []string
	add := func(ext string) {
		ext = strings.TrimSpace(ext)
		if ext == "" {
			return
		}
		if !strings.HasPrefix(ext, ".") {
			ext = "." + ext
		}
		key := strings.ToUpper(ext)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, key)
	}
	for _, ext := range strings.Split(current, ";") {
		add(ext)
	}
	for _, ext := range required {
		add(ext)
	}
	return strings.Join(out, ";")
}

func probeWindowsPATH() string {
	// Read fresh User + Machine registry PATH combined with the PowerShell
	// session PATH (which also captures profile-managed toolchains like fnm/mise).
	script := `$u = [Environment]::GetEnvironmentVariable('Path','User'); ` +
		`$m = [Environment]::GetEnvironmentVariable('Path','Machine'); ` +
		`$p = ($env:Path, $u, $m | Where-Object { $_ }) -join ';'; ` +
		`[Console]::Out.Write('` + pathMarkerBegin + `' + $p + '` + pathMarkerEnd + `')`

	shells := []string{"pwsh.exe", "powershell.exe"}
	for _, sh := range shells {
		bin, err := exec.LookPath(sh)
		if err != nil {
			continue
		}
		// Try with profile first to pick up fnm/nvm/custom profile PATH additions,
		// then fall back to -NoProfile in case a user profile is slow or broken.
		if p := runWindowsPSProbe(bin, false, script, 2500*time.Millisecond); p != "" {
			return p
		}
		if p := runWindowsPSProbe(bin, true, script, 1500*time.Millisecond); p != "" {
			return p
		}
	}
	return ""
}

func runWindowsPSProbe(shellBin string, noProfile bool, script string, timeout time.Duration) string {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	args := []string{"-NoLogo", "-NonInteractive"}
	if noProfile {
		args = append(args, "-NoProfile")
	}
	args = append(args, "-Command", script)
	cmd := exec.CommandContext(ctx, shellBin, args...)
	cmd.Stdin = bytes.NewReader(nil)
	process.HideConsoleWindow(cmd)
	out, err := cmd.Output()
	if err != nil && len(out) == 0 {
		return ""
	}
	return extractMarkedPATH(string(out))
}

func defaultPOSIXShell(goos string, exists func(string) bool) string {
	if goos == "darwin" {
		return "/bin/zsh"
	}
	// On Linux (.desktop / Wayland / systemd user sessions), $SHELL can be empty
	// and /bin/sh is often dash (which does not read ~/.bashrc or ~/.zshrc).
	for _, candidate := range []string{"/bin/bash", "/usr/bin/bash", "/bin/zsh", "/usr/bin/zsh"} {
		if exists != nil && exists(candidate) {
			return candidate
		}
	}
	return "/bin/sh"
}

func probeLoginShellPATH() string {
	shell := strings.TrimSpace(os.Getenv("SHELL"))
	if shell == "" {
		shell = defaultPOSIXShell(runtime.GOOS, func(p string) bool {
			fi, err := os.Stat(p)
			return err == nil && !fi.IsDir()
		})
	}
	// Try interactive login shell first because macOS users commonly export
	// PATH additions (nvm, brew shellenv, ~/.local/bin) in ~/.zshrc or ~/.bashrc.
	if p := runShellPATHProbe(shell, true, 2500*time.Millisecond); p != "" {
		return p
	}
	// Fallback to non-interactive login shell if an interactive rc plugin hangs/fails.
	return runShellPATHProbe(shell, false, 1500*time.Millisecond)
}

func shellProbeArgs(shell string, interactive bool) []string {
	base := filepath.Base(shell)
	var script string
	if base == "fish" {
		script = `printf '` + pathMarkerBegin + `%s` + pathMarkerEnd + `' (string join : -- $PATH)`
	} else {
		script = `printf '` + pathMarkerBegin + `%s` + pathMarkerEnd + `' "$PATH"`
	}
	if interactive {
		return []string{"-l", "-i", "-c", script}
	}
	return []string{"-l", "-c", script}
}

func runShellPATHProbe(shell string, interactive bool, timeout time.Duration) string {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, shell, shellProbeArgs(shell, interactive)...)
	// Detached EOF stdin prevents interactive prompts in user rc files from hanging.
	cmd.Stdin = bytes.NewReader(nil)
	process.HideConsoleWindow(cmd)
	out, err := cmd.Output()
	if err != nil && len(out) == 0 {
		return ""
	}
	return extractMarkedPATH(string(out))
}

func extractMarkedPATH(out string) string {
	start := strings.Index(out, pathMarkerBegin)
	if start < 0 {
		return ""
	}
	rest := out[start+len(pathMarkerBegin):]
	end := strings.Index(rest, pathMarkerEnd)
	if end < 0 {
		return ""
	}
	return strings.TrimSpace(rest[:end])
}

func mergePATH(shellPATH, currentPATH string, fallbackDirs []string) string {
	return mergePATHList(shellPATH, currentPATH, fallbackDirs, os.PathListSeparator, runtime.GOOS == "windows")
}

func mergePATHList(shellPATH, currentPATH string, fallbackDirs []string, sep rune, caseInsensitive bool) string {
	sepStr := string(sep)
	seen := make(map[string]bool)
	var out []string
	addEntry := func(dir string, mustExist bool) {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			return
		}
		key := dir
		if caseInsensitive {
			key = strings.ToLower(strings.TrimRight(dir, `\/`))
		}
		if seen[key] {
			return
		}
		if mustExist {
			fi, err := os.Stat(dir)
			if err != nil || !fi.IsDir() {
				return
			}
		}
		seen[key] = true
		out = append(out, dir)
	}
	// Login shell / registry entries come first so user-installed toolchains
	// (nvm, Homebrew, ~/.local/bin, %APPDATA%\npm) win over system shims.
	for _, dir := range strings.Split(shellPATH, sepStr) {
		addEntry(dir, false)
	}
	for _, dir := range strings.Split(currentPATH, sepStr) {
		addEntry(dir, false)
	}
	for _, dir := range fallbackDirs {
		addEntry(dir, true)
	}
	return strings.Join(out, sepStr)
}

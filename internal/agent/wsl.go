package agent

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"time"

	"mycode/internal/process"
)

type wslCLI struct {
	launcher string
	distro   string
	pathEnv  string
	home     string
	dshTUI   bool
}

type wslRun struct {
	cli     *wslCLI
	hostDir string
	images  []string
	files   []string
}

const wslProbe = `PATH="$PATH:$HOME/.local/bin:$HOME/.codex/packages/standalone/current/bin:$HOME/.opencode/bin:$HOME/.hermes/bin:$HOME/.dsh/bin:$HOME/.factory/bin:$HOME/.kimi-code/bin:$HOME/.grok/bin:$HOME/.mimocode/bin:$HOME/.zcode/bin:$HOME/.pi/agent/bin:$HOME/.antigravity/antigravity/bin"
printf "mycode-wsl\000%s\000%s\000%s\000" "$WSL_DISTRO_NAME" "$PATH" "$HOME"
for bin do
  candidate=$(command -v "$bin")
  if [ "$bin" = cursor-agent ] && [ "$candidate" -ef "$(command -v grok)" ]; then continue; fi
  if [ "$bin" = zcode ] && [ -z "$candidate" ] && command -v node >/dev/null; then
    IFS=:
    set -f
    for dir in $PATH; do
      if [ -f "$dir/zcode.cjs" ]; then candidate="$dir/zcode.cjs"; break; fi
    done
    unset IFS
  fi
  case "$candidate" in
    /*) if [ -f "$candidate" ]; then printf "%s\000%s\000" "$bin" "$candidate"; fi ;;
  esac
done
profile="${DSH_HOME:-$HOME/.dsh}/profiles/tui"
if [ -e "$profile" ] || [ -e "$profile.yaml" ] || [ -e "$profile.yml" ]; then printf "dsh-tui\0001\000"; fi
printf "\000"`

func detectWSLCLIs(ctx context.Context) map[Provider]CLIStatus {
	if runtime.GOOS != "windows" {
		return nil
	}
	launcher, err := exec.LookPath("wsl.exe")
	if err != nil {
		return nil
	}
	return probeWSLCLIs(ctx, launcher)
}

func probeWSLCLIs(ctx context.Context, launcher string) map[Provider]CLIStatus {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	var bins []string
	for _, p := range cliProviders {
		bins = append(bins, BinaryName(p))
	}
	// These arguments are executable names from BinaryName, not user input.
	// The inner sh parses the probe regardless of the configured login shell.
	login := `exec /bin/sh -c '` + wslProbe + `' mycode ` + strings.Join(bins, " ")
	args := []string{"--cd", "~", "--exec", "/bin/sh", "-c", `
login=$1; probe=$2; shift 2
"${SHELL:-/bin/sh}" -lic "$login" || exec /bin/sh -c "$probe" mycode "$@"`, "mycode", login, wslProbe}
	cmd := exec.CommandContext(ctx, launcher, append(args, bins...)...)
	process.HideConsoleWindow(cmd)
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	return parseWSLCLIs(launcher, string(out))
}

func parseWSLCLIs(launcher, output string) map[Provider]CLIStatus {
	_, payload, found := strings.Cut(output, "mycode-wsl\x00")
	if !found {
		return nil
	}
	header := strings.SplitN(payload, "\x00", 4)
	if len(header) != 4 || header[0] == "" || strings.ContainsAny(header[0], `/\`) || !strings.HasPrefix(header[2], "/") {
		return nil
	}
	// Relative PATH entries from the login shell would resolve against the
	// worktree at launch time and could pick up a different executable.
	var dirs []string
	for _, dir := range strings.Split(header[1], ":") {
		if strings.HasPrefix(dir, "/") {
			dirs = append(dirs, dir)
		}
	}
	paths := make(map[string]string, len(cliProviders))
	rest := header[3]
	for !strings.HasPrefix(rest, "\x00") {
		bin, tail, ok := strings.Cut(rest, "\x00")
		if !ok {
			return nil
		}
		path, tail, ok := strings.Cut(tail, "\x00")
		if !ok {
			return nil
		}
		paths[bin], rest = path, tail
	}
	wsl := &wslCLI{launcher: launcher, distro: header[0], home: header[2], pathEnv: strings.Join(dirs, ":"), dshTUI: paths["dsh-tui"] == "1"}
	statuses := make(map[Provider]CLIStatus, len(paths))
	for _, p := range cliProviders {
		bin := BinaryName(p)
		path := paths[bin]
		if strings.HasPrefix(path, "/") {
			statuses[p] = CLIStatus{Provider: p, Binary: bin, Installed: true, Path: path, wsl: wsl}
		}
	}
	return statuses
}

func wslEnv(current string, overrides []string) string {
	// Export MyCode's per-process overrides through WSLENV without putting their
	// values in argv. Preserve the user's mappings for unrelated variables.
	names := []string{"MYCODE_HOOK_URL", "MYCODE_THREAD_ID"}
	for _, entry := range overrides {
		name, _, _ := strings.Cut(entry, "=")
		if name != "" {
			names = append(names, name)
		}
	}
	var mappings []string
	for _, entry := range strings.Split(current, ":") {
		name, _, _ := strings.Cut(entry, "/")
		if name != "" && !slices.Contains(names, name) {
			mappings = append(mappings, entry)
		}
	}
	return "WSLENV=" + strings.Join(append(mappings, names...), ":")
}

func (w *wslCLI) command(dir, binary string, args ...string) []string {
	if dir == "" {
		dir = "~"
	}
	return append([]string{w.launcher, "--distribution", w.distro, "--cd", dir, "--exec", "/usr/bin/env", "PATH=" + w.pathEnv, binary}, args...)
}

func (w *wslCLI) workDir(hostPath string) (string, error) {
	path := strings.ReplaceAll(hostPath, `\`, "/")
	server, rest, _ := strings.Cut(strings.TrimPrefix(path, "//"), "/")
	if strings.HasPrefix(path, "//") && (strings.EqualFold(server, "wsl.localhost") || strings.EqualFold(server, "wsl$")) {
		distro, path, _ := strings.Cut(rest, "/")
		if !strings.EqualFold(distro, w.distro) {
			return "", fmt.Errorf("WSL path %q is outside the %s distribution", hostPath, w.distro)
		}
		return "/" + path, nil
	}
	return hostPath, nil
}

func (w *wslCLI) linuxPaths(ctx context.Context, paths []string) ([]string, error) {
	converted := make([]string, len(paths))
	var windowsPaths []string
	var indices []int
	for i, path := range paths {
		dir, err := w.workDir(path)
		if err != nil {
			return nil, err
		}
		if dir == "" || (strings.HasPrefix(dir, "/") && !strings.HasPrefix(dir, "//")) {
			converted[i] = dir
			continue
		}
		windowsPaths = append(windowsPaths, dir)
		indices = append(indices, i)
	}
	if len(windowsPaths) == 0 {
		return converted, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	// WSL may mount drives outside /mnt. Ask the selected distribution and
	// keep paths separate from the shell script, even if they contain spaces.
	argv := w.command("", "/bin/sh", "-c", `for file do path=$(wslpath -a -u "$file") || exit; printf "%s\000" "$path"; done`, "mycode")
	cmd := exec.CommandContext(ctx, argv[0], append(argv[1:], windowsPaths...)...)
	process.HideConsoleWindow(cmd)
	cmd.WaitDelay = time.Second
	output, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("convert Windows paths for WSL: %w", err)
	}
	translated := strings.Split(string(output), "\x00")
	if len(translated) != len(indices)+1 || translated[len(translated)-1] != "" {
		return nil, fmt.Errorf("WSL returned incomplete path translations")
	}
	for i, at := range indices {
		if !strings.HasPrefix(translated[i], "/") {
			return nil, fmt.Errorf("WSL could not translate path %q", windowsPaths[i])
		}
		converted[at] = translated[i]
	}
	return converted, nil
}

func (w *wslCLI) linuxRequest(ctx context.Context, req RunRequest) (RunRequest, error) {
	paths := []string{req.WorktreePath}
	paths = append(paths, req.AddDirs...)
	paths = append(paths, req.Images...)
	paths = append(paths, req.Files...)
	converted, err := w.linuxPaths(ctx, paths)
	if err != nil {
		return RunRequest{}, err
	}
	startImages := 1 + len(req.AddDirs)
	startFiles := startImages + len(req.Images)
	req.wsl = &wslRun{cli: w, hostDir: req.WorktreePath, images: converted[startImages:startFiles], files: converted[startFiles:]}
	req.WorktreePath = firstNonEmpty(converted[0], w.home)
	req.AddDirs = converted[1:startImages]
	for i, path := range req.Images {
		req.Prompt = strings.ReplaceAll(req.Prompt, "[Attached image: "+path+"]", "[Attached image: "+converted[startImages+i]+"]")
	}
	for i, path := range req.Files {
		req.Prompt = strings.ReplaceAll(req.Prompt, "[Attached file: "+path+"]", "[Attached file: "+converted[startFiles+i]+"]")
	}
	// Codex opens image paths itself. Other runners encode images
	// from the original Windows path on the MyCode side of the protocol.
	if req.Provider == ProviderCodex {
		req.Images = req.wsl.images
	}
	return req, nil
}

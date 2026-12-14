package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// CommandRunner abstracts external ssh/scp execution for deterministic unit tests.
type CommandRunner func(ctx context.Context, name string, args ...string) ([]byte, error)

func defaultCommandRunner(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	return cmd.CombinedOutput()
}

// ToolInfo captures one probed remote development CLI binary.
type ToolInfo struct {
	Name      string `json:"name"`
	Installed bool   `json:"installed"`
	Version   string `json:"version,omitempty"`
}

// ProbeResult captures a comprehensive single-round-trip remote dev machine checkup.
type ProbeResult struct {
	Reachable       bool                `json:"reachable"`
	LatencyMs       int64               `json:"latency_ms,omitempty"`
	CheckedAt       time.Time           `json:"checked_at,omitempty"`
	Error           string              `json:"error,omitempty"`
	Hostname        string              `json:"hostname,omitempty"`
	OS              string              `json:"os,omitempty"`
	Arch            string              `json:"arch,omitempty"`
	Kernel          string              `json:"kernel,omitempty"`
	CPUCores        int                 `json:"cpu_cores,omitempty"`
	MemTotalMB      int                 `json:"mem_total_mb,omitempty"`
	MemUsedMB       int                 `json:"mem_used_mb,omitempty"`
	DiskFree        string              `json:"disk_free,omitempty"`
	LoadAvg         string              `json:"load_avg,omitempty"`
	Tools           map[string]ToolInfo `json:"tools,omitempty"`
	ServeBinaryPath string              `json:"serve_binary_path,omitempty"`
	ServeSHA256     string              `json:"serve_sha256,omitempty"`
	ServeRunning    bool                `json:"serve_running,omitempty"`
	ServePID        int                 `json:"serve_pid,omitempty"`
}

// DeployResult reports the outcome of a SHA-256-verified remote mycode-serve deploy.
type DeployResult struct {
	Uploaded     bool        `json:"uploaded"`
	LocalBinary  string      `json:"local_binary"`
	LocalSHA256  string      `json:"local_sha256"`
	RemoteBinary string      `json:"remote_binary"`
	Probe        ProbeResult `json:"probe"`
}

var probedToolNames = []string{"git", "docker", "go", "node", "python3", "claude", "codex", "mycode-serve"}

// ProbeRemoteHost executes one single-round-trip SSH checkup collecting platform,
// resources, dev toolchain availability, and mycode-serve daemon state.
func ProbeRemoteHost(ctx context.Context, host HostEntry, run CommandRunner) ProbeResult {
	if run == nil {
		run = defaultCommandRunner
	}
	started := time.Now()
	if err := host.Validate(); err != nil {
		return ProbeResult{Error: err.Error(), CheckedAt: time.Now().UTC()}
	}
	norm := host.Normalized()
	remoteDir := strings.TrimRight(norm.RemoteServeDir, "/")
	remoteDirExpr := remoteShellPathExpr(remoteDir)
	remoteBinExpr := remoteDirExpr + "/mycode-serve"
	remotePidExpr := remoteDirExpr + "/serve.pid"

	script := fmt.Sprintf(`
printf 'OS=%%s\n' "$(uname -s 2>/dev/null)"
printf 'ARCH=%%s\n' "$(uname -m 2>/dev/null)"
printf 'HOST=%%s\n' "$(hostname 2>/dev/null)"
printf 'KERNEL=%%s\n' "$(uname -r 2>/dev/null)"
printf 'CORES=%%s\n' "$(nproc 2>/dev/null || sysctl -n hw.ncpu 2>/dev/null || echo 0)"
if [ -r /proc/meminfo ]; then
  mt=$(awk '/^MemTotal:/ {printf "%%d", $2/1024}' /proc/meminfo)
  ma=$(awk '/^MemAvailable:/ {printf "%%d", $2/1024}' /proc/meminfo)
  if [ -n "$mt" ] && [ -n "$ma" ]; then mu=$((mt - ma)); else mu=0; fi
  printf 'MEM=%%s/%%s\n' "$mu" "$mt"
elif command -v sysctl >/dev/null 2>&1; then
  mt=$(sysctl -n hw.memsize 2>/dev/null | awk '{printf "%%d", $1/1048576}')
  printf 'MEM=0/%%s\n' "${mt:-0}"
fi
if [ -r /proc/loadavg ]; then
  printf 'LOAD=%%s\n' "$(awk '{print $1" "$2" "$3}' /proc/loadavg)"
else
  printf 'LOAD=%%s\n' "$(uptime 2>/dev/null | sed 's/.*load averages*: *//')"
fi
printf 'DISK=%%s\n' "$(df -h "$HOME" 2>/dev/null | awk 'NR==2 {print $4" free ("$5" used)"}')"
if [ -x %s ]; then
  sha=$((sha256sum %s 2>/dev/null || shasum -a 256 %s 2>/dev/null) | awk '{print $1}')
  printf 'SERVE_SHA=%%s\n' "${sha:-NONE}"
else
  printf 'SERVE_SHA=NONE\n'
fi
if [ -r %s ]; then
  pid=$(cat %s 2>/dev/null | tr -dc '0-9')
  if [ -n "$pid" ] && kill -0 "$pid" 2>/dev/null; then
    printf 'SERVE_PID=%%s\n' "$pid"
  else
    printf 'SERVE_PID=0\n'
  fi
else
  printf 'SERVE_PID=0\n'
fi
for t in git docker go node python3 claude codex; do
  if command -v "$t" >/dev/null 2>&1; then
    v=$("$t" --version 2>/dev/null | head -n 1 | cut -c 1-48)
    printf 'TOOL:%%s=%%s\n' "$t" "${v:-ok}"
  else
    printf 'TOOL:%%s=NONE\n' "$t"
  fi
done
if [ -x %s ]; then
  v=$(%s --version 2>/dev/null | head -n 1 | cut -c 1-48)
  printf 'TOOL:mycode-serve=%%s\n' "${v:-installed}"
elif command -v mycode-serve >/dev/null 2>&1; then
  v=$(mycode-serve --version 2>/dev/null | head -n 1 | cut -c 1-48)
  printf 'TOOL:mycode-serve=%%s\n' "${v:-installed}"
else
  printf 'TOOL:mycode-serve=NONE\n'
fi
`, remoteBinExpr, remoteBinExpr, remoteBinExpr, remotePidExpr, remotePidExpr, remoteBinExpr, remoteBinExpr)

	args, err := norm.BuildSSHArgs(script)
	if err != nil {
		return ProbeResult{Error: err.Error(), CheckedAt: time.Now().UTC()}
	}
	out, err := run(ctx, "ssh", args...)
	latency := time.Since(started).Milliseconds()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return ProbeResult{
			Reachable: false,
			LatencyMs: latency,
			CheckedAt: time.Now().UTC(),
			Error:     compactErrorLine(msg),
		}
	}
	res := parseProbeOutput(string(out), remoteDir+"/mycode-serve")
	res.Reachable = true
	res.LatencyMs = latency
	res.CheckedAt = time.Now().UTC()
	return res
}

func parseProbeOutput(raw, remoteBinPath string) ProbeResult {
	res := ProbeResult{
		ServeBinaryPath: remoteBinPath,
		Tools:           make(map[string]ToolInfo, len(probedToolNames)),
	}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		switch {
		case k == "OS":
			res.OS = strings.ToLower(v)
		case k == "ARCH":
			res.Arch = normalizeRemoteArch(v)
		case k == "HOST":
			res.Hostname = v
		case k == "KERNEL":
			res.Kernel = v
		case k == "CORES":
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				res.CPUCores = n
			}
		case k == "MEM":
			if usedStr, totStr, ok := strings.Cut(v, "/"); ok {
				res.MemUsedMB, _ = strconv.Atoi(strings.TrimSpace(usedStr))
				res.MemTotalMB, _ = strconv.Atoi(strings.TrimSpace(totStr))
			}
		case k == "LOAD":
			res.LoadAvg = v
		case k == "DISK":
			res.DiskFree = v
		case k == "SERVE_SHA":
			if len(v) == 64 && !strings.EqualFold(v, "NONE") {
				res.ServeSHA256 = strings.ToLower(v)
			}
		case k == "SERVE_PID":
			if pid, err := strconv.Atoi(v); err == nil && pid > 0 {
				res.ServePID = pid
				res.ServeRunning = true
			}
		case strings.HasPrefix(k, "TOOL:"):
			tool := strings.TrimPrefix(k, "TOOL:")
			if strings.EqualFold(v, "NONE") || v == "" {
				res.Tools[tool] = ToolInfo{Name: tool, Installed: false}
			} else {
				res.Tools[tool] = ToolInfo{Name: tool, Installed: true, Version: cleanToolVersion(tool, v)}
			}
		}
	}
	return res
}

func cleanToolVersion(tool, raw string) string {
	s := strings.TrimSpace(raw)
	for _, p := range []string{"git version ", "go version ", "Docker version ", "Python ", "mycode-serve "} {
		if strings.HasPrefix(s, p) {
			s = strings.TrimSpace(strings.TrimPrefix(s, p))
		}
	}
	if fields := strings.Fields(s); len(fields) > 0 {
		tok := strings.TrimRight(fields[0], ",")
		if tool == "go" && strings.HasPrefix(tok, "go") {
			return strings.TrimPrefix(tok, "go")
		}
		if len(tok) <= 28 {
			return tok
		}
	}
	if len(s) > 28 {
		return s[:28]
	}
	return s
}

// ResolveLocalMyCodeServeBinary finds a matching local mycode-serve executable for targetOS/targetArch.
func ResolveLocalMyCodeServeBinary(customPath, targetOS, targetArch string) (string, error) {
	if custom := strings.TrimSpace(customPath); custom != "" {
		p := expandLocalHome(custom)
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p, nil
		}
		return "", fmt.Errorf("ssh-remote: configured mycode-serve binary not found: %s", p)
	}
	if envBin := strings.TrimSpace(os.Getenv("MYCODE_SERVE_BIN")); envBin != "" {
		p := expandLocalHome(envBin)
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p, nil
		}
	}
	var candidates []string
	if targetOS != "" && targetArch != "" {
		suffix := fmt.Sprintf("mycode-serve-%s-%s", targetOS, targetArch)
		candidates = append(candidates,
			filepath.Join("bin", suffix),
			filepath.Join(expandLocalHome("~/.mycode/bin"), suffix),
		)
	}
	if targetOS == "" || (targetOS == runtime.GOOS && (targetArch == "" || targetArch == runtime.GOARCH)) {
		candidates = append(candidates,
			filepath.Join("bin", "mycode-serve"),
			expandLocalHome("~/.mycode/bin/mycode-serve"),
		)
		if p, err := exec.LookPath("mycode-serve"); err == nil {
			candidates = append(candidates, p)
		}
	}
	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			return c, nil
		}
	}
	if targetOS != "" && targetArch != "" && (targetOS != runtime.GOOS || targetArch != runtime.GOARCH) {
		return "", fmt.Errorf("ssh-remote: no local %s/%s mycode-serve binary found (run `make build-linux` or specify binary path)", targetOS, targetArch)
	}
	return "", errors.New("ssh-remote: local mycode-serve binary not found (run `make build-serve` or set binary path)")
}

// DeployMyCodeServe uploads localBinaryPath to host's RemoteServeDir/mycode-serve atomically,
// skipping scp upload when the remote SHA-256 already matches.
func DeployMyCodeServe(ctx context.Context, host HostEntry, localBinaryPath string, run CommandRunner) (DeployResult, error) {
	if run == nil {
		run = defaultCommandRunner
	}
	if err := host.Validate(); err != nil {
		return DeployResult{}, err
	}
	norm := host.Normalized()
	probe := ProbeRemoteHost(ctx, norm, run)
	if !probe.Reachable {
		return DeployResult{Probe: probe}, errors.New(probe.Error)
	}
	binPath, err := ResolveLocalMyCodeServeBinary(localBinaryPath, probe.OS, probe.Arch)
	if err != nil {
		return DeployResult{Probe: probe}, err
	}
	localSHA, err := fileSHA256(binPath)
	if err != nil {
		return DeployResult{Probe: probe}, fmt.Errorf("ssh-remote: hash local binary: %w", err)
	}
	res := DeployResult{
		LocalBinary:  binPath,
		LocalSHA256:  localSHA,
		RemoteBinary: probe.ServeBinaryPath,
		Probe:        probe,
	}
	if probe.ServeSHA256 == localSHA {
		return res, nil
	}

	remoteDirExpr := remoteShellPathExpr(strings.TrimRight(norm.RemoteServeDir, "/"))
	mkdirArgs, err := norm.BuildSSHArgs("mkdir -p " + remoteDirExpr)
	if err != nil {
		return res, err
	}
	if out, err := run(ctx, "ssh", mkdirArgs...); err != nil {
		return res, fmt.Errorf("ssh-remote: remote mkdir failed: %v (%s)", err, compactErrorLine(string(out)))
	}

	remoteTmp := probe.ServeBinaryPath + ".upload"
	scpArgs, err := norm.BuildSCPArgs(binPath, remoteTmp)
	if err != nil {
		return res, err
	}
	if out, err := run(ctx, "scp", scpArgs...); err != nil {
		return res, fmt.Errorf("ssh-remote: scp upload failed: %v (%s)", err, compactErrorLine(string(out)))
	}

	remoteTmpExpr := remoteShellPathExpr(remoteTmp)
	remoteBinExpr := remoteShellPathExpr(probe.ServeBinaryPath)
	installCmd := fmt.Sprintf("chmod 0700 %s && mv -f %s %s", remoteTmpExpr, remoteTmpExpr, remoteBinExpr)
	installArgs, err := norm.BuildSSHArgs(installCmd)
	if err != nil {
		return res, err
	}
	if out, err := run(ctx, "ssh", installArgs...); err != nil {
		return res, fmt.Errorf("ssh-remote: finalize remote binary failed: %v (%s)", err, compactErrorLine(string(out)))
	}

	res.Uploaded = true
	res.Probe.ServeSHA256 = localSHA
	return res, nil
}

// StartRemoteServe launches remote mycode-serve detached on 127.0.0.1:<RemoteServePort>.
func StartRemoteServe(ctx context.Context, host HostEntry, run CommandRunner) (int, error) {
	if run == nil {
		run = defaultCommandRunner
	}
	if err := host.Validate(); err != nil {
		return 0, err
	}
	norm := host.Normalized()
	remoteDirExpr := remoteShellPathExpr(strings.TrimRight(norm.RemoteServeDir, "/"))
	binExpr := remoteDirExpr + "/mycode-serve"
	logExpr := remoteDirExpr + "/serve.log"
	pidExpr := remoteDirExpr + "/serve.pid"

	cmdStr := fmt.Sprintf(`
if [ ! -x %s ]; then echo "MISSING_BINARY"; exit 2; fi
if [ -r %s ]; then
  old=$(cat %s 2>/dev/null | tr -dc '0-9')
  if [ -n "$old" ] && kill -0 "$old" 2>/dev/null; then
    echo "PID=$old"
    exit 0
  fi
fi
mkdir -p %s
nohup %s --addr 127.0.0.1:%d > %s 2>&1 < /dev/null &
pid=$!
echo "$pid" > %s
sleep 0.2
if kill -0 "$pid" 2>/dev/null; then
  echo "PID=$pid"
else
  echo "FAILED"
  tail -n 10 %s 2>/dev/null
  exit 1
fi
`, binExpr, pidExpr, pidExpr, remoteDirExpr, binExpr, norm.RemoteServePort, logExpr, pidExpr, logExpr)

	args, err := norm.BuildSSHArgs(cmdStr)
	if err != nil {
		return 0, err
	}
	out, err := run(ctx, "ssh", args...)
	text := strings.TrimSpace(string(out))
	if err != nil {
		if strings.Contains(text, "MISSING_BINARY") {
			return 0, errors.New("ssh-remote: mycode-serve not deployed on remote host yet")
		}
		return 0, fmt.Errorf("ssh-remote: start mycode-serve failed: %s", compactErrorLine(text))
	}
	for _, line := range strings.Split(text, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "PID="); ok {
			if pid, perr := strconv.Atoi(strings.TrimSpace(v)); perr == nil && pid > 0 {
				return pid, nil
			}
		}
	}
	return 0, nil
}

// StopRemoteServe stops a detached remote mycode-serve process tracked by serve.pid.
func StopRemoteServe(ctx context.Context, host HostEntry, run CommandRunner) error {
	if run == nil {
		run = defaultCommandRunner
	}
	if err := host.Validate(); err != nil {
		return err
	}
	norm := host.Normalized()
	pidExpr := remoteShellPathExpr(strings.TrimRight(norm.RemoteServeDir, "/")) + "/serve.pid"
	cmdStr := fmt.Sprintf(`if [ -r %s ]; then pid=$(cat %s 2>/dev/null | tr -dc '0-9'); if [ -n "$pid" ]; then kill "$pid" 2>/dev/null || true; fi; rm -f %s; fi; echo STOPPED`, pidExpr, pidExpr, pidExpr)
	args, err := norm.BuildSSHArgs(cmdStr)
	if err != nil {
		return err
	}
	if out, err := run(ctx, "ssh", args...); err != nil {
		return fmt.Errorf("ssh-remote: stop mycode-serve failed: %s", compactErrorLine(string(out)))
	}
	return nil
}

// FetchRemoteServeLog returns the latest 25 lines from remote mycode-serve's serve.log.
func FetchRemoteServeLog(ctx context.Context, host HostEntry, run CommandRunner) (string, error) {
	if run == nil {
		run = defaultCommandRunner
	}
	if err := host.Validate(); err != nil {
		return "", err
	}
	norm := host.Normalized()
	logExpr := remoteShellPathExpr(strings.TrimRight(norm.RemoteServeDir, "/")) + "/serve.log"
	cmdStr := fmt.Sprintf(`if [ -r %s ]; then tail -n 25 %s; else echo "(no serve.log yet)"; fi`, logExpr, logExpr)
	args, err := norm.BuildSSHArgs(cmdStr)
	if err != nil {
		return "", err
	}
	out, err := run(ctx, "ssh", args...)
	if err != nil {
		return "", fmt.Errorf("ssh-remote: fetch serve.log failed: %s", compactErrorLine(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func normalizeRemoteArch(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "x86_64", "amd64":
		return "amd64"
	case "aarch64", "arm64":
		return "arm64"
	default:
		return strings.ToLower(strings.TrimSpace(raw))
	}
}

func compactErrorLine(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "unknown ssh error"
	}
	lines := strings.Split(raw, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line != "" {
			if len(line) > 160 {
				return line[:160] + "…"
			}
			return line
		}
	}
	return raw
}

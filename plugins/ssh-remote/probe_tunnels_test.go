package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestProbeRemoteHostAndParsers(t *testing.T) {
	// Invalid host fails before calling runner.
	called := false
	res := ProbeRemoteHost(context.Background(), HostEntry{Host: "-oEvil"}, func(_ context.Context, _ string, _ ...string) ([]byte, error) {
		called = true
		return nil, nil
	})
	if called || res.Reachable || res.Error == "" || res.CheckedAt.IsZero() {
		t.Fatalf("expected immediate validation error without runner invocation, got %+v (called=%v)", res, called)
	}

	host := HostEntry{ID: "h1", Name: "dev1", Host: "10.0.0.10", User: "ubuntu"}.Normalized()

	// Runner error with stderr output.
	resErrOut := ProbeRemoteHost(context.Background(), host, func(_ context.Context, _ string, _ ...string) ([]byte, error) {
		return []byte("Warning: Permanently added...\nPermission denied (publickey).\n"), errors.New("exit status 255")
	})
	if resErrOut.Reachable || resErrOut.Error != "Permission denied (publickey)." {
		t.Fatalf("expected compacted stderr error, got %+v", resErrOut)
	}

	// Runner error with empty output falls back to err.Error().
	resErrEmpty := ProbeRemoteHost(context.Background(), host, func(_ context.Context, _ string, _ ...string) ([]byte, error) {
		return nil, errors.New("ssh: connection refused")
	})
	if resErrEmpty.Reachable || resErrEmpty.Error != "ssh: connection refused" {
		t.Fatalf("expected fallback err.Error(), got %+v", resErrEmpty)
	}

	// Rich multi-arch/edge-case output parsing.
	validSHA := strings.Repeat("A", 64)
	resOK := ProbeRemoteHost(context.Background(), host, func(_ context.Context, _ string, _ ...string) ([]byte, error) {
		return []byte(strings.Join([]string{
			"malformed line without equals",
			"",
			"OS=Darwin",
			"ARCH=x86_64",
			"HOST=mac-mini",
			"KERNEL=23.6.0",
			"CORES=12",
			"MEM=0/32768",
			"LOAD=1.20 1.05 0.99",
			"DISK=210Gi free (42% used)",
			"SERVE_SHA=" + validSHA,
			"SERVE_PID=777",
			"TOOL:git=git version 2.46.0",
			"TOOL:docker=Docker version 27.0.1, build deadbeef",
			"TOOL:go=go version go1.24.1 darwin/amd64",
			"TOOL:node=v22.5.0",
			"TOOL:python3=Python 3.12.4",
			"TOOL:claude=NONE",
			"TOOL:codex=",
			"TOOL:mycode-serve=mycode-serve 0.3.0",
		}, "\n")), nil
	})
	if !resOK.Reachable || resOK.OS != "darwin" || resOK.Arch != "amd64" || resOK.Hostname != "mac-mini" || resOK.Kernel != "23.6.0" {
		t.Fatalf("unexpected platform fields: %+v", resOK)
	}
	if resOK.CPUCores != 12 || resOK.MemUsedMB != 0 || resOK.MemTotalMB != 32768 || resOK.LoadAvg != "1.20 1.05 0.99" || resOK.DiskFree != "210Gi free (42% used)" {
		t.Fatalf("unexpected resource fields: %+v", resOK)
	}
	if resOK.ServeSHA256 != strings.ToLower(validSHA) || !resOK.ServeRunning || resOK.ServePID != 777 {
		t.Fatalf("unexpected serve state: %+v", resOK)
	}
	if resOK.Tools["go"].Version != "1.24.1" || resOK.Tools["docker"].Version != "27.0.1" || resOK.Tools["python3"].Version != "3.12.4" || resOK.Tools["mycode-serve"].Version != "0.3.0" {
		t.Fatalf("unexpected tool versions: %+v", resOK.Tools)
	}
	if resOK.Tools["claude"].Installed || resOK.Tools["codex"].Installed {
		t.Fatalf("expected claude and codex to be not installed: %+v", resOK.Tools)
	}

	// Non-64-char SHA and zero/negative PID should not be marked deployed/running.
	badMeta := parseProbeOutput("OS=FreeBSD\nARCH=riscv64\nCORES=0\nSERVE_SHA=short\nSERVE_PID=0\n", "/tmp/bin")
	if badMeta.OS != "freebsd" || badMeta.Arch != "riscv64" || badMeta.CPUCores != 0 || badMeta.ServeSHA256 != "" || badMeta.ServeRunning {
		t.Fatalf("unexpected badMeta probe result: %+v", badMeta)
	}
}

func TestCleanToolVersionNormalizeArchAndCompactErrorLine(t *testing.T) {
	// cleanToolVersion cases
	longTok := strings.Repeat("x", 40)
	cases := []struct {
		tool, raw, want string
	}{
		{"git", "git version 2.43.0 (Apple Git-146)", "2.43.0"},
		{"go", "go version go1.24.2 linux/amd64", "1.24.2"},
		{"docker", "Docker version 27.1.1, build 6312585", "27.1.1"},
		{"python3", "Python 3.11.9", "3.11.9"},
		{"mycode-serve", "mycode-serve 1.2.3", "1.2.3"},
		{"custom", longTok + " extra", longTok[:28]},
		{"custom", "", ""},
	}
	for _, tc := range cases {
		if got := cleanToolVersion(tc.tool, tc.raw); got != tc.want {
			t.Errorf("cleanToolVersion(%q, %q) = %q, want %q", tc.tool, tc.raw, got, tc.want)
		}
	}

	// normalizeRemoteArch cases
	for raw, want := range map[string]string{
		"x86_64":  "amd64",
		"AMD64":   "amd64",
		"aarch64": "arm64",
		"ARM64":   "arm64",
		"riscv64": "riscv64",
	} {
		if got := normalizeRemoteArch(raw); got != want {
			t.Errorf("normalizeRemoteArch(%q) = %q, want %q", raw, got, want)
		}
	}

	// compactErrorLine cases
	if got := compactErrorLine("   \n\t  "); got != "unknown ssh error" {
		t.Fatalf("compactErrorLine blank = %q", got)
	}
	if got := compactErrorLine("line1\n  line2  \n\n"); got != "line2" {
		t.Fatalf("compactErrorLine multi = %q", got)
	}
	longErr := strings.Repeat("E", 200)
	gotLong := compactErrorLine(longErr)
	if !strings.HasSuffix(gotLong, "…") || len([]rune(gotLong)) != 161 {
		t.Fatalf("compactErrorLine truncation failed: len=%d val=%q", len([]rune(gotLong)), gotLong)
	}
}

func TestResolveLocalMyCodeServeBinary(t *testing.T) {
	workDir := t.TempDir()
	homeDir := t.TempDir()
	emptyPathDir := t.TempDir()
	t.Chdir(workDir)
	t.Setenv("HOME", homeDir)
	t.Setenv("PATH", emptyPathDir)
	t.Setenv("MYCODE_SERVE_BIN", "")

	// 1. Custom path: missing and directory both error.
	if _, err := ResolveLocalMyCodeServeBinary(filepath.Join(workDir, "nope"), "linux", "amd64"); err == nil {
		t.Fatal("expected error for missing custom path")
	}
	if _, err := ResolveLocalMyCodeServeBinary(workDir, "linux", "amd64"); err == nil {
		t.Fatal("expected error when custom path is a directory")
	}

	// 2. Custom path with ~/ expansion succeeds.
	customFile := filepath.Join(homeDir, "custom-serve")
	if err := os.WriteFile(customFile, []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := ResolveLocalMyCodeServeBinary("~/custom-serve", "linux", "amd64")
	if err != nil || got != customFile {
		t.Fatalf("custom path resolution = (%q, %v), want %q", got, err, customFile)
	}

	// 3. Not found error messages: cross-platform vs same-platform.
	otherOS := "linux"
	if runtime.GOOS == "linux" {
		otherOS = "darwin"
	}
	if _, err := ResolveLocalMyCodeServeBinary("", otherOS, "amd64"); err == nil || !strings.Contains(err.Error(), "make build-linux") {
		t.Fatalf("expected cross-OS error mentioning make build-linux, got %v", err)
	}
	if _, err := ResolveLocalMyCodeServeBinary("", runtime.GOOS, runtime.GOARCH); err == nil || !strings.Contains(err.Error(), "make build-serve") {
		t.Fatalf("expected same-OS error mentioning make build-serve, got %v", err)
	}

	// 4. MYCODE_SERVE_BIN env var.
	envBin := filepath.Join(workDir, "env-serve")
	if err := os.WriteFile(envBin, []byte("env"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MYCODE_SERVE_BIN", envBin)
	got, err = ResolveLocalMyCodeServeBinary("", otherOS, "amd64")
	if err != nil || got != envBin {
		t.Fatalf("MYCODE_SERVE_BIN resolution = (%q, %v), want %q", got, err, envBin)
	}
	t.Setenv("MYCODE_SERVE_BIN", filepath.Join(workDir, "missing-env-bin"))

	// 5. ~/.mycode/bin/mycode-serve-<os>-<arch>
	homeBinDir := filepath.Join(homeDir, ".mycode", "bin")
	if err := os.MkdirAll(homeBinDir, 0o755); err != nil {
		t.Fatal(err)
	}
	homeTargetBin := filepath.Join(homeBinDir, fmt.Sprintf("mycode-serve-%s-arm64", otherOS))
	if err := os.WriteFile(homeTargetBin, []byte("home-bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err = ResolveLocalMyCodeServeBinary("", otherOS, "arm64")
	if err != nil || got != homeTargetBin {
		t.Fatalf("home bin resolution = (%q, %v), want %q", got, err, homeTargetBin)
	}

	// 6. Relative bin/mycode-serve-<os>-<arch> takes priority over ~/.mycode/bin.
	relBinDir := filepath.Join(workDir, "bin")
	if err := os.MkdirAll(relBinDir, 0o755); err != nil {
		t.Fatal(err)
	}
	relTargetBin := filepath.Join(relBinDir, fmt.Sprintf("mycode-serve-%s-arm64", otherOS))
	if err := os.WriteFile(relTargetBin, []byte("rel-bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err = ResolveLocalMyCodeServeBinary("", otherOS, "arm64")
	if err != nil || got != filepath.Join("bin", fmt.Sprintf("mycode-serve-%s-arm64", otherOS)) {
		t.Fatalf("rel bin resolution = (%q, %v)", got, err)
	}

	// 7. PATH fallback for same OS/arch when bin/ and ~/.mycode/bin don't have generic mycode-serve.
	pathBin := filepath.Join(emptyPathDir, "mycode-serve")
	if err := os.WriteFile(pathBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err = ResolveLocalMyCodeServeBinary("", runtime.GOOS, runtime.GOARCH)
	if err != nil || got != pathBin {
		t.Fatalf("PATH fallback resolution = (%q, %v), want %q", got, err, pathBin)
	}
}

func TestDeployAndRemoteServeLifecycle(t *testing.T) {
	tmp := t.TempDir()
	localBin := filepath.Join(tmp, "mycode-serve")
	if err := os.WriteFile(localBin, []byte("serve-binary-bytes"), 0o755); err != nil {
		t.Fatal(err)
	}
	sha, err := fileSHA256(localBin)
	if err != nil || len(sha) != 64 {
		t.Fatalf("fileSHA256 = (%q, %v)", sha, err)
	}
	if _, err := fileSHA256(filepath.Join(tmp, "missing")); err == nil {
		t.Fatal("expected fileSHA256 error on missing file")
	}
	if _, err := fileSHA256(tmp); err == nil {
		t.Fatal("expected fileSHA256 error on directory")
	}

	badHost := HostEntry{Host: "-oEvil"}
	if _, err := DeployMyCodeServe(context.Background(), badHost, localBin, nil); err == nil {
		t.Fatal("expected DeployMyCodeServe validation error")
	}
	if _, err := StartRemoteServe(context.Background(), badHost, nil); err == nil {
		t.Fatal("expected StartRemoteServe validation error")
	}
	if err := StopRemoteServe(context.Background(), badHost, nil); err == nil {
		t.Fatal("expected StopRemoteServe validation error")
	}
	if _, err := FetchRemoteServeLog(context.Background(), badHost, nil); err == nil {
		t.Fatal("expected FetchRemoteServeLog validation error")
	}

	host := HostEntry{ID: "h-srv", Name: "srv", Host: "10.0.0.5", User: "dev", RemoteServePort: 9420}.Normalized()

	// Deploy fails when probe unreachable.
	if _, err := DeployMyCodeServe(context.Background(), host, localBin, func(_ context.Context, _ string, _ ...string) ([]byte, error) {
		return []byte("host unreachable"), errors.New("exit 255")
	}); err == nil || !strings.Contains(err.Error(), "host unreachable") {
		t.Fatalf("expected unreachable deploy error, got %v", err)
	}

	probeOKOutput := []byte("OS=Linux\nARCH=x86_64\nSERVE_SHA=NONE\nSERVE_PID=0\n")

	// Deploy fails when local binary missing.
	if _, err := DeployMyCodeServe(context.Background(), host, filepath.Join(tmp, "nope"), func(_ context.Context, _ string, _ ...string) ([]byte, error) {
		return probeOKOutput, nil
	}); err == nil {
		t.Fatal("expected deploy error when local binary not found")
	}

	// Deploy failure at each remote step: mkdir, scp, finalize.
	for _, failStep := range []string{"mkdir", "scp", "chmod"} {
		_, err := DeployMyCodeServe(context.Background(), host, localBin, func(_ context.Context, name string, args ...string) ([]byte, error) {
			joined := strings.Join(args, " ")
			if name == "ssh" && strings.Contains(joined, "SERVE_SHA=") {
				return probeOKOutput, nil
			}
			if failStep == "mkdir" && name == "ssh" && strings.Contains(joined, "mkdir -p") {
				return []byte("mkdir permission denied"), errors.New("exit 1")
			}
			if failStep == "scp" && name == "scp" {
				return []byte("scp broken pipe"), errors.New("exit 1")
			}
			if failStep == "chmod" && name == "ssh" && strings.Contains(joined, "chmod 0700") {
				return []byte("mv failed"), errors.New("exit 1")
			}
			return []byte("OK"), nil
		})
		if err == nil {
			t.Fatalf("expected deploy error at step %s", failStep)
		}
	}

	// StartRemoteServe: missing binary, generic error, PID parsed, and no-PID output.
	if _, err := StartRemoteServe(context.Background(), host, func(_ context.Context, _ string, _ ...string) ([]byte, error) {
		return []byte("MISSING_BINARY\n"), errors.New("exit 2")
	}); err == nil || !strings.Contains(err.Error(), "not deployed") {
		t.Fatalf("expected not deployed error, got %v", err)
	}
	if _, err := StartRemoteServe(context.Background(), host, func(_ context.Context, _ string, _ ...string) ([]byte, error) {
		return []byte("FAILED\naddress already in use\n"), errors.New("exit 1")
	}); err == nil || !strings.Contains(err.Error(), "address already in use") {
		t.Fatalf("expected start failure with compacted log, got %v", err)
	}
	pid, err := StartRemoteServe(context.Background(), host, func(_ context.Context, _ string, _ ...string) ([]byte, error) {
		return []byte("starting...\nPID=4321\n"), nil
	})
	if err != nil || pid != 4321 {
		t.Fatalf("StartRemoteServe PID = (%d, %v), want 4321", pid, err)
	}
	pidZero, err := StartRemoteServe(context.Background(), host, func(_ context.Context, _ string, _ ...string) ([]byte, error) {
		return []byte("started silently\n"), nil
	})
	if err != nil || pidZero != 0 {
		t.Fatalf("StartRemoteServe no-PID = (%d, %v), want (0, nil)", pidZero, err)
	}

	// StopRemoteServe: success and error.
	if err := StopRemoteServe(context.Background(), host, func(_ context.Context, _ string, _ ...string) ([]byte, error) {
		return []byte("STOPPED\n"), nil
	}); err != nil {
		t.Fatalf("StopRemoteServe unexpected err: %v", err)
	}
	if err := StopRemoteServe(context.Background(), host, func(_ context.Context, _ string, _ ...string) ([]byte, error) {
		return []byte("ssh timeout"), errors.New("exit 255")
	}); err == nil || !strings.Contains(err.Error(), "ssh timeout") {
		t.Fatalf("StopRemoteServe expected error, got %v", err)
	}

	// FetchRemoteServeLog: success and error.
	logText, err := FetchRemoteServeLog(context.Background(), host, func(_ context.Context, _ string, _ ...string) ([]byte, error) {
		return []byte("  line1\nline2  \n"), nil
	})
	if err != nil || logText != "line1\nline2" {
		t.Fatalf("FetchRemoteServeLog = (%q, %v)", logText, err)
	}
	if _, err := FetchRemoteServeLog(context.Background(), host, func(_ context.Context, _ string, _ ...string) ([]byte, error) {
		return []byte("connection lost"), errors.New("exit 255")
	}); err == nil || !strings.Contains(err.Error(), "connection lost") {
		t.Fatalf("FetchRemoteServeLog expected error, got %v", err)
	}
}

func TestBuildTunnelArgsTunnelManagerAndHelpers(t *testing.T) {
	hostA := HostEntry{ID: "host-a", Name: "alpha", Host: "10.0.0.1", User: "dev", Port: 2222}.Normalized()
	hostB := HostEntry{ID: "host-b", Name: "beta", Host: "10.0.0.2", User: "dev"}.Normalized()
	rule := PortForwardRule{ID: "pf-app", Label: "App", LocalPort: 18080, RemoteHost: "127.0.0.1", RemotePort: 8080}

	// BuildTunnelArgs guardrails
	if _, err := BuildTunnelArgs(HostEntry{Host: "-oEvil"}, rule, 18080); err == nil {
		t.Fatal("expected BuildTunnelArgs error for invalid host")
	}
	if _, err := BuildTunnelArgs(hostA, PortForwardRule{RemotePort: 0}, 18080); err == nil {
		t.Fatal("expected BuildTunnelArgs error for invalid rule")
	}
	for _, badPort := range []int{0, -1, 65536} {
		if _, err := BuildTunnelArgs(hostA, rule, badPort); err == nil {
			t.Errorf("expected BuildTunnelArgs error for localPort=%d", badPort)
		}
	}

	args, err := BuildTunnelArgs(hostA, rule, 18080)
	if err != nil {
		t.Fatalf("BuildTunnelArgs: %v", err)
	}
	joined := strings.Join(args, " ")
	wantSuffix := "-N -o ExitOnForwardFailure=yes -L 127.0.0.1:18080:127.0.0.1:8080 -- dev@10.0.0.1"
	if !strings.HasSuffix(joined, wantSuffix) {
		t.Fatalf("unexpected tunnel args: %q (want suffix %q)", joined, wantSuffix)
	}

	// allocateLocalPort
	port, err := allocateLocalPort()
	if err != nil || port <= 0 || port > 65535 {
		t.Fatalf("allocateLocalPort() = (%d, %v)", port, err)
	}

	// escapeAppleScriptString
	if got := escapeAppleScriptString(`ssh -- 'u@h' "cd \"$HOME\""`); got != `ssh -- 'u@h' \"cd \\\"$HOME\\\"\"` {
		t.Fatalf("escapeAppleScriptString = %q", got)
	}

	// OpenLocalTerminal rejects invalid host before touching OS/processes
	if _, err := OpenLocalTerminal(HostEntry{Host: "-oEvil"}, "auto"); err == nil {
		t.Fatal("expected OpenLocalTerminal validation error for invalid host")
	}

	// TunnelManager state machine (including zero-value map initialization, error path, crash notification, sorting)
	tm := &TunnelManager{} // deliberately nil map to verify lazy init
	defer tm.StopAll()

	// Validation errors in Start
	if _, err := tm.Start(context.Background(), HostEntry{Host: "-oBad"}, rule); err == nil {
		t.Fatal("expected Start error for invalid host")
	}
	if _, err := tm.Start(context.Background(), hostA, PortForwardRule{RemotePort: 0}); err == nil {
		t.Fatal("expected Start error for invalid rule")
	}

	// startProcess failure returns error and LastError
	tm.startProcess = func(_ context.Context, _ []string) (func() error, error) {
		return nil, errors.New("ssh binary missing")
	}
	failSt, err := tm.Start(context.Background(), hostA, rule)
	if err == nil || failSt.Running || failSt.LastError != "ssh binary missing" || tm.ActiveCount() != 0 {
		t.Fatalf("unexpected startProcess error state: st=%+v err=%v active=%d", failSt, err, tm.ActiveCount())
	}

	// Unexpected process exit records LastError deterministically (synchronized via entry.done, no sleep).
	crashCh := make(chan error, 1)
	tm.startProcess = func(ctx context.Context, _ []string) (func() error, error) {
		return func() error {
			select {
			case err := <-crashCh:
				return err
			case <-ctx.Done():
				return nil
			}
		}, nil
	}
	stCrash, err := tm.Start(context.Background(), hostA, PortForwardRule{ID: "pf-crash", Label: "Crash", LocalPort: 19001, RemotePort: 9001})
	if err != nil || !stCrash.Running || stCrash.LocalPort != 19001 || stCrash.LocalURL != "http://127.0.0.1:19001" {
		t.Fatalf("start crash tunnel: %+v err=%v", stCrash, err)
	}
	tm.mu.Lock()
	crashDone := tm.tunnels[tunnelKey(hostA.ID, "pf-crash")].done
	tm.mu.Unlock()

	crashCh <- errors.New("bind: address already in use\nchannel_setup_fwd_listener failed")
	<-crashDone

	afterCrash := tm.Status(hostA.ID, "pf-crash")
	if afterCrash.Running || afterCrash.LastError != "channel_setup_fwd_listener failed" {
		t.Fatalf("expected crashed tunnel status with LastError, got %+v", afterCrash)
	}
	if tm.ActiveCount() != 0 {
		t.Fatalf("expected ActiveCount 0 after crash, got %d", tm.ActiveCount())
	}

	// Unknown status & stop no-op
	unk := tm.Status("no-host", "no-rule")
	if unk.Running || unk.HostID != "no-host" || unk.RuleID != "no-rule" {
		t.Fatalf("unexpected unknown status: %+v", unk)
	}
	tm.Stop("no-host", "no-rule")

	// Multi-host, multi-rule ListActive stable sorting (hostID ASC, remotePort ASC)
	tm.startProcess = func(ctx context.Context, _ []string) (func() error, error) {
		return func() error {
			<-ctx.Done()
			return nil
		}, nil
	}
	if _, err := tm.Start(context.Background(), hostB, PortForwardRule{ID: "b1", Label: "B-9000", RemotePort: 9000}); err != nil {
		t.Fatal(err)
	}
	if _, err := tm.Start(context.Background(), hostA, PortForwardRule{ID: "a2", Label: "A-8080", RemotePort: 8080}); err != nil {
		t.Fatal(err)
	}
	if _, err := tm.Start(context.Background(), hostA, PortForwardRule{ID: "a1", Label: "A-3000", RemotePort: 3000}); err != nil {
		t.Fatal(err)
	}
	active := tm.ListActive()
	if len(active) != 3 {
		t.Fatalf("expected 3 active tunnels, got %d", len(active))
	}
	if active[0].HostID != "host-a" || active[0].RemotePort != 3000 ||
		active[1].HostID != "host-a" || active[1].RemotePort != 8080 ||
		active[2].HostID != "host-b" || active[2].RemotePort != 9000 {
		t.Fatalf("ListActive not sorted by HostID, RemotePort: %+v", active)
	}

	// Re-starting an existing key stops the previous tunnel and replaces it cleanly.
	restarted, err := tm.Start(context.Background(), hostA, PortForwardRule{ID: "a1", Label: "A-3000-new", RemotePort: 3000})
	if err != nil || !restarted.Running || restarted.Label != "A-3000-new" || tm.ActiveCount() != 3 {
		t.Fatalf("restart tunnel failed: st=%+v err=%v active=%d", restarted, err, tm.ActiveCount())
	}

	tm.StopAll()
	if tm.ActiveCount() != 0 {
		t.Fatalf("expected 0 active tunnels after StopAll, got %d", tm.ActiveCount())
	}
}
